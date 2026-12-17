package emailstudio

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"regexp"
	"strings"
	ttmpl "text/template"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/email"
)

func jsonMarshal(value any) ([]byte, error) { return json.Marshal(value) }

func jsonUnmarshal(raw models.JSONB, target any) error { return json.Unmarshal(raw, target) }

// live reports whether a real provider call is permitted. The frontend cannot
// influence this: it is the process configuration (MAIL_PROVIDER,
// MAIL_SEND_LIVE) plus the presence of a sender.
func (s *Service) live() bool {
	return s.cfg.Live && s.cfg.Provider == "brevo" && s.sender != nil
}

// processEvent renders and sends the email for one outbox event. It runs on a
// delivery worker, never on the dispatcher goroutine. It is a no-op unless the
// merchant enabled the matching email automation, and the unique idempotency
// key on email_sends makes repeated delivery safe.
func (s *Service) processEvent(ctx context.Context, businessID uuid.UUID, outboxType string, payload map[string]any) {
	definition, ok := EventDefinitionForOutbox(outboxType)
	if !ok || !definition.Available {
		return
	}
	automation, err := s.delivery.GetAutomation(ctx, businessID, definition.Key)
	if err != nil {
		return
	}
	if !automation.Enabled || automation.TemplateID == nil {
		return
	}
	template, err := s.delivery.GetTemplate(ctx, businessID, *automation.TemplateID)
	if err != nil {
		s.logger.Warn("email automation template is missing",
			"module", "emailstudio", "event_key", definition.Key, "template_id", automation.TemplateID)
		return
	}
	typeMatches := template.EmailType == definition.EmailType
	// Older low-stock automations were saved with a campaign template before
	// stock alerts had their own email type. Keep them working.
	if !typeMatches && definition.Key == "low_stock" && template.EmailType == "campaign" {
		typeMatches = true
	}
	if !typeMatches {
		s.logger.Warn("email automation template type does not match the event",
			"module", "emailstudio", "event_key", definition.Key,
			"business_id", businessID, "template_id", template.ID,
			"template_type", template.EmailType, "expected_type", definition.EmailType)
		return
	}
	if template.PublishedVersion == nil {
		return
	}
	version, err := s.delivery.PublishedVersion(ctx, template.ID, *template.PublishedVersion)
	if err != nil {
		return
	}
	blocks, err := ParseBlocks(version.Blocks)
	if err != nil {
		return
	}
	settings, err := s.delivery.GetSettings(ctx, businessID)
	if err != nil {
		return
	}
	s.applyDefaults(settings)

	var (
		entityID  string
		recipient string
		data      map[string]any
	)
	if definition.Key == "low_stock" {
		// Stock warnings belong to the merchant, not to a customer.
		recipient = strings.TrimSpace(settings.LowStockAlertEmail)
		if recipient == "" {
			merchant, loadErr := s.delivery.MerchantEmail(ctx, businessID)
			if loadErr != nil || strings.TrimSpace(merchant) == "" {
				return
			}
			recipient = strings.TrimSpace(merchant)
		}
		entityID = entityIDFromPayload(payload, CustomerEmailContext{})
		if entityID == "" {
			entityID = uuid.NewString()
		}
		data = s.buildData(ctx, businessID, template.EmailType, nil, settings)
		applyCustomerData(data, CustomerEmailContext{Email: recipient})
		applyInventoryData(data, payload)
	} else if orderID, hasOrder := orderIDFromPayload(payload); hasOrder {
		order, loadErr := s.delivery.LoadOrderContext(ctx, businessID, orderID)
		if loadErr != nil {
			s.logger.Warn("email event order could not be loaded",
				"module", "emailstudio", "event_key", definition.Key,
				"business_id", businessID, "order_id", orderID, "error", loadErr)
			return
		}
		if order.CustomerEmail == "" {
			s.recordFailure(ctx, businessID, automation, definition.Key, orderID.String(),
				"The customer has no email address on this order.")
			return
		}
		entityID = order.OrderID.String()
		recipient = order.CustomerEmail
		data = s.buildData(ctx, businessID, template.EmailType, order, settings)
	} else {
		customer := customerFromPayload(payload)
		entityID = entityIDFromPayload(payload, customer)
		if entityID == "" || customer.Email == "" {
			// Non-order events can involve a customer with no email address
			// (for example a WhatsApp lead). There is nothing to send and no
			// failure to show the merchant.
			return
		}
		recipient = customer.Email
		data = s.buildData(ctx, businessID, template.EmailType, nil, settings)
		applyCustomerData(data, customer)
	}
	result, err := RenderEmail(template.EmailType, blocks, data, *settings)
	if err != nil {
		s.recordFailure(ctx, businessID, automation, definition.Key, entityID, err.Error())
		return
	}
	subject := strings.TrimSpace(automation.Subject)
	if subject == "" {
		subject = subjectFor(template.EmailType)
	}
	subject = resolveText(subject, data)
	variables, _ := json.Marshal(result.Used)
	category := "transactional"
	if isMarketingType(template.EmailType) {
		category = "marketing"
	}

	send := &Send{
		BusinessID: businessID, AutomationID: &automation.ID, TemplateID: &template.ID,
		TemplateVersion: *template.PublishedVersion, EventKey: definition.Key,
		EntityID: entityID, Category: category,
		Recipient: recipient, Subject: subject,
		Provider: s.cfg.Provider, IdempotencyKey: sendKey(businessID, definition.Key, entityID, *template.PublishedVersion),
		HTML: result.HTML, Variables: models.JSONB(variables), QueuedAt: s.now(),
	}
	live := s.live()
	if !live {
		send.Status = "dry_run"
		send.DryRun = true
	}
	created, err := s.delivery.CreateSendIfAbsent(ctx, send)
	if err != nil {
		s.logger.Error("email send could not be recorded", "module", "emailstudio", "error", err)
		return
	}
	if !created {
		return
	}
	if !live {
		s.logger.Info("email rendered but not sent (sending is not live)",
			"module", "emailstudio", "event_key", definition.Key,
			"business_id", businessID, "send_id", send.ID, "provider", s.cfg.Provider)
		return
	}
	s.deliver(ctx, send, recipient, subject, result, settings)
}

// SendTest renders a template with sample order data and sends it to the
// signed-in user only. The recipient is never taken from the request body.
func (s *Service) SendTest(ctx context.Context, businessID, templateID, userID uuid.UUID) (*SendDTO, error) {
	if s.userEmail == nil {
		return nil, fmt.Errorf("your account email could not be resolved")
	}
	recipient, err := s.userEmail(ctx, userID)
	if err != nil || strings.TrimSpace(recipient) == "" {
		return nil, fmt.Errorf("add an email address to your account before sending a test")
	}
	template, err := s.delivery.GetTemplate(ctx, businessID, templateID)
	if err != nil {
		return nil, err
	}
	blocks, err := ParseBlocks(template.Blocks)
	if err != nil {
		return nil, err
	}
	settings, err := s.delivery.GetSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	s.applyDefaults(settings)
	data := s.buildData(ctx, businessID, template.EmailType, nil, settings)
	result, err := RenderEmail(template.EmailType, blocks, data, *settings)
	if err != nil {
		return nil, err
	}
	subject := "Test: " + subjectFor(template.EmailType)
	version := 0
	if template.PublishedVersion != nil {
		version = *template.PublishedVersion
	}
	send := &Send{
		BusinessID: businessID, TemplateID: &template.ID, TemplateVersion: version,
		EventKey: "test", EntityID: uuid.NewString(), Category: "transactional",
		Recipient: recipient, Subject: subject, Provider: s.cfg.Provider,
		IdempotencyKey: "test_" + uuid.NewString(), HTML: result.HTML,
		Variables: models.JSONB(`[]`), QueuedAt: s.now(),
	}
	live := s.live()
	if !live {
		send.Status = "dry_run"
		send.DryRun = true
	}
	if _, err := s.delivery.CreateSendIfAbsent(ctx, send); err != nil {
		return nil, err
	}
	if live {
		s.deliver(ctx, send, recipient, subject, result, settings)
	}
	stored, err := s.delivery.GetSend(ctx, businessID, send.ID)
	if err != nil {
		return nil, err
	}
	dto := SendDTO{
		ID: stored.ID.String(), Recipient: stored.Recipient, Subject: stored.Subject,
		Status: stored.Status, TemplateVersion: stored.TemplateVersion, DryRun: stored.DryRun,
		CreatedAt: stored.CreatedAt, Error: stored.Error,
	}
	return &dto, nil
}

func (s *Service) deliver(ctx context.Context, send *Send, recipient, subject string, result RenderResult, settings *Settings) {
	// The merchant's default sender, when they have one, is the address the
	// customer sees. It is only ever a provider-verified address; otherwise the
	// platform address is used.
	fromName := strings.TrimSpace(settings.FromName)
	fromAddress := ""
	if s.repo != nil {
		if sender, err := s.repo.DefaultSenderAddress(ctx, send.BusinessID); err == nil && sender != nil {
			fromName, fromAddress = sender.Name, sender.Email
		}
	}
	message := email.Message{
		To: recipient, Subject: subject, HTML: result.HTML, Text: result.Text,
		ReplyTo:     strings.TrimSpace(settings.ReplyTo),
		From:        fromName,
		FromAddress: fromAddress,
	}
	// Marketing mail carries the system unsubscribe address where the
	// provider supports the header. The rendered footer is the source of
	// truth: only campaign and welcome templates render the link, so its
	// presence here means this send is marketing mail. Transactional order
	// mail never renders it and never gets the header.
	if url := unsubscribeURLFromHTML(result.HTML); url != "" && email.IsSafeURL(url) {
		message.ListUnsubscribe = url
	}
	messageID, err := s.sender.SendWithID(ctx, message)
	if err != nil {
		reason := friendlySendError(err)
		if markErr := s.delivery.MarkSendFailed(ctx, send.ID, "failed", reason); markErr != nil {
			s.logger.Error("email failure could not be recorded", "module", "emailstudio", "error", markErr)
		}
		s.logger.Warn("email could not be sent",
			"module", "emailstudio", "send_id", send.ID, "error", err)
		return
	}
	if err := s.delivery.MarkSendAccepted(ctx, send.ID, messageID); err != nil {
		s.logger.Error("email acceptance could not be recorded", "module", "emailstudio", "error", err)
	}
	// Billing is keyed on the provider message id, so a retry after a timeout
	// cannot charge the merchant twice for one accepted email.
	if s.usage != nil && messageID != "" {
		if err := s.usage.RecordEmailDelivery(ctx, send.BusinessID, s.cfg.Provider, messageID, s.now()); err != nil {
			s.logger.Warn("email delivery could not be billed",
				"module", "emailstudio", "send_id", send.ID, "error", err)
		}
	}
}

func (s *Service) recordFailure(ctx context.Context, businessID uuid.UUID, automation *Automation, eventKey, entityID, reason string) {
	variables, _ := json.Marshal([]string{})
	send := &Send{
		BusinessID: businessID, AutomationID: &automation.ID, EventKey: eventKey,
		EntityID: entityID, Recipient: "", Subject: "", Provider: s.cfg.Provider,
		Status: "failed", Error: reason,
		IdempotencyKey: sendKey(businessID, eventKey, entityID, 0),
		Variables:      models.JSONB(variables), QueuedAt: s.now(),
	}
	if _, err := s.delivery.CreateSendIfAbsent(ctx, send); err != nil {
		s.logger.Error("failed email could not be recorded", "module", "emailstudio", "error", err)
		return
	}
	s.logger.Warn("email could not be rendered",
		"module", "emailstudio", "event_key", eventKey, "business_id", businessID, "reason", reason)
}

// buildData merges store identity and the real order into the sample fixture,
// so every registered variable resolves to either the event's data or an empty
// string, never to "<no value>".
func (s *Service) buildData(ctx context.Context, businessID uuid.UUID, emailType string, order *OrderEmailContext, settings *Settings) map[string]any {
	data := SampleData(emailType)
	store, _ := data["store"].(map[string]any)
	links, _ := data["links"].(map[string]any)
	if name, err := s.delivery.BusinessName(ctx, businessID); err == nil && strings.TrimSpace(name) != "" {
		store["name"] = name
	}
	if settings.LogoURL != "" {
		store["logo_url"] = settings.LogoURL
	} else {
		store["logo_url"] = ""
	}
	if settings.FooterAddress != "" {
		store["address"] = settings.FooterAddress
	}
	if settings.ReplyTo != "" {
		store["support_email"] = settings.ReplyTo
	}
	if base := strings.TrimRight(s.cfg.StoreBaseURL, "/"); base != "" {
		store["website"] = base
		links["store_url"] = base
	}
	if order == nil {
		return data
	}
	applyCustomerData(data, CustomerEmailContext{
		FirstName: order.CustomerFirst, LastName: order.CustomerLast,
		Email: order.CustomerEmail, Phone: order.CustomerPhone,
	})

	orderData, _ := data["order"].(map[string]any)
	orderData["number"] = order.OrderNumber
	orderData["currency"] = order.Currency
	orderData["total"] = formatMoney(order.Total, order.Currency)
	orderData["subtotal"] = formatMoney(order.Subtotal, order.Currency)
	orderData["discount_total"] = formatMoney(order.Discount, order.Currency)
	orderData["delivery_fee"] = formatMoney(order.DeliveryFee, order.Currency)
	orderData["payment_status"] = order.PaymentStatus
	orderData["status"] = order.OrderStatus
	orderData["created_at"] = order.CreatedAt.Format("2 January 2006")
	items := make([]map[string]any, 0, len(order.Items))
	for _, item := range order.Items {
		items = append(items, map[string]any{
			"name": item.Name, "variant": item.Variant, "quantity": item.Quantity,
			"image_url": "", "line_total": formatMoney(item.Total, order.Currency),
		})
	}
	orderData["items"] = items

	shipping, _ := data["shipping"].(map[string]any)
	shipping["carrier"] = order.Carrier
	shipping["tracking_number"] = order.TrackingNumber
	shipping["tracking_url"] = order.TrackingURL
	if base := strings.TrimRight(s.cfg.StoreBaseURL, "/"); base != "" {
		links["order_url"] = base + "/orders/" + order.OrderNumber
		links["unsubscribe_url"] = base + "/unsubscribe"
	}
	return data
}

// applyCustomerData writes the recipient facts shared by order and non-order
// emails into the template data map.
func applyCustomerData(data map[string]any, customer CustomerEmailContext) {
	values, _ := data["customer"].(map[string]any)
	if values == nil {
		values = map[string]any{}
		data["customer"] = values
	}
	values["first_name"] = customer.FirstName
	values["last_name"] = customer.LastName
	values["email"] = customer.Email
	values["phone"] = customer.Phone
}

// applyInventoryData copies the low-stock event payload into the template data
// so merchant alerts show the real variant values instead of sample data.
func applyInventoryData(data map[string]any, payload map[string]any) {
	raw, _ := payload["inventory"].(map[string]any)
	if raw == nil {
		raw = payload
	}
	values, _ := data["inventory"].(map[string]any)
	if values == nil {
		values = map[string]any{}
		data["inventory"] = values
	}
	formatNumber := func(value any) string {
		switch typed := value.(type) {
		case float64:
			if typed == float64(int64(typed)) {
				return fmt.Sprintf("%d", int64(typed))
			}
			return fmt.Sprintf("%g", typed)
		case float32:
			return fmt.Sprintf("%g", typed)
		default:
			return fmt.Sprint(value)
		}
	}
	for _, key := range []string{"product_title", "sku"} {
		if value, ok := raw[key].(string); ok {
			values[key] = strings.TrimSpace(value)
		}
	}
	for _, key := range []string{"stock_quantity", "low_stock_threshold"} {
		if value, ok := raw[key]; ok && value != nil {
			values[key] = formatNumber(value)
		}
	}
}

// customerFromPayload reads the customer block emitted for welcome and cart
// events. Missing fields resolve to empty strings, never to placeholders.
func customerFromPayload(payload map[string]any) CustomerEmailContext {
	raw, ok := payload["customer"].(map[string]any)
	if !ok {
		raw = payload
	}
	if raw == nil {
		return CustomerEmailContext{}
	}
	read := func(key string) string {
		value, _ := raw[key].(string)
		return strings.TrimSpace(value)
	}
	id, _ := uuid.Parse(read("id"))
	return CustomerEmailContext{
		CustomerID: id, FirstName: read("first_name"), LastName: read("last_name"),
		Email: read("email"), Phone: read("phone"),
	}
}

// entityIDFromPayload chooses the stable id used for idempotency. A cart event
// belongs to its conversation; other customer events belong to the customer.
func entityIDFromPayload(payload map[string]any, customer CustomerEmailContext) string {
	if raw, ok := payload["entity_id"].(string); ok && strings.TrimSpace(raw) != "" {
		return strings.TrimSpace(raw)
	}
	if raw, ok := payload["conversation_id"].(string); ok && strings.TrimSpace(raw) != "" {
		return strings.TrimSpace(raw)
	}
	if customer.CustomerID != uuid.Nil {
		return customer.CustomerID.String()
	}
	return ""
}

func orderIDFromPayload(payload map[string]any) (uuid.UUID, bool) {
	if payload == nil {
		return uuid.Nil, false
	}
	order, ok := payload["order"].(map[string]any)
	if !ok {
		return uuid.Nil, false
	}
	raw, _ := order["id"].(string)
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return uuid.Nil, false
	}
	return id, true
}

func sendKey(businessID uuid.UUID, eventKey, entityID string, version int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d", businessID, eventKey, entityID, version)))
	return hex.EncodeToString(sum[:])
}

var tagPattern = regexp.MustCompile(`<[^>]*>`)

// unsubscribeURLFromHTML reads the system unsubscribe address back out of
// the rendered footer link, so the header and the visible link always match.
func unsubscribeURLFromHTML(document string) string {
	const marker = `href="`
	idx := strings.Index(document, marker+"http")
	// Find the unsubscribe anchor by its link text position instead: search
	// for the href that precedes >Unsubscribe<.
	anchor := strings.Index(document, ">Unsubscribe</a>")
	if anchor < 0 {
		return ""
	}
	start := strings.LastIndex(document[:anchor], marker)
	if start < 0 {
		return ""
	}
	start += len(marker)
	end := strings.Index(document[start:], `"`)
	if end < 0 {
		return ""
	}
	_ = idx
	return document[start : start+end]
}

// plainText is the fallback body for clients that refuse HTML.
func plainText(document string) string {
	text := tagPattern.ReplaceAllString(document, " ")
	text = html.UnescapeString(text)
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 4000 {
		text = text[:4000]
	}
	return text
}

// resolveText renders variables inside a subject line. It uses text/template
// (not html/template) because a subject is not markup.
func resolveText(value string, data map[string]any) string {
	compiled, _, _, err := compileVariables(value, allVariablePaths)
	if err != nil {
		return value
	}
	template, err := ttmpl.New("subject").Option("missingkey=zero").Parse(compiled)
	if err != nil {
		return value
	}
	var out strings.Builder
	if err := template.Execute(&out, data); err != nil {
		return value
	}
	return strings.TrimSpace(out.String())
}

// friendlySendError keeps provider internals out of the merchant's activity
// list while still saying what to fix.
func friendlySendError(err error) string {
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "sender") || strings.Contains(message, "from"):
		return "The sending address was rejected. Check the sender in email settings."
	case strings.Contains(message, "recipient") || strings.Contains(message, "email"):
		return "The recipient address was rejected by the provider."
	case strings.Contains(message, "api-key") || strings.Contains(message, "unauthorized") || strings.Contains(message, "401"):
		return "The email provider rejected our credentials."
	case strings.Contains(message, "timeout") || strings.Contains(message, "deadline"):
		return "The email provider did not respond in time."
	}
	return "The email provider could not accept this message."
}

// logSend is kept small and structured; bodies, variables and recipients never
// reach the logs.
func logSend(logger *slog.Logger, send *Send) {
	logger.Info("email send recorded",
		"module", "emailstudio",
		"send_id", send.ID,
		"business_id", send.BusinessID,
		"event_key", send.EventKey,
		"status", send.Status,
		"dry_run", send.DryRun,
		"at", time.Now().UTC().Format(time.RFC3339),
	)
}

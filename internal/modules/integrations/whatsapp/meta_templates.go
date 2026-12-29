package whatsapp

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
)

// biztikaTemplates are the four utility templates Biztika sends when the
// 24 hour customer-service window is closed. Param order must match the
// senders in the conversations module:
// {{1}} store name, {{2}} customer name, {{3}} number or count, {{4}} money or status.
var biztikaTemplates = []meta.CreateTemplateRequest{
	{
		Name: "order_confirmed", Category: "UTILITY", Language: "en_US",
		Components: []meta.TemplateComponent{{
			Type:    "BODY",
			Text:    "Hi {{2}}, {{1}} confirms your payment for order {{3}} ({{4}}). We are preparing your order now. Reply here if you need anything.",
			Example: &meta.TemplateExample{BodyText: [][]string{{"Your Store", "Ada", "ORD-1001", "NGN 12,500.00"}}},
		}},
	},
	{
		Name: "delivery_update", Category: "UTILITY", Language: "en_US",
		Components: []meta.TemplateComponent{{
			Type:    "BODY",
			Text:    "Hi {{2}}, {{1}} has an update on order {{3}}: {{4}}. Reply here if you need help.",
			Example: &meta.TemplateExample{BodyText: [][]string{{"Your Store", "Ada", "ORD-1001", "your parcel is on its way to you now"}}},
		}},
	},
	{
		Name: "payment_reminder", Category: "UTILITY", Language: "en_US",
		Components: []meta.TemplateComponent{{
			Type:    "BODY",
			Text:    "Hi {{2}}, {{1}} reminds you that order {{3}} ({{4}}) is still waiting for payment. Please complete your payment so we can prepare your order.",
			Example: &meta.TemplateExample{BodyText: [][]string{{"Your Store", "Ada", "ORD-1001", "NGN 12,500.00"}}},
		}},
	},
	{
		Name: "abandoned_cart", Category: "UTILITY", Language: "en_US",
		Components: []meta.TemplateComponent{{
			Type:    "BODY",
			Text:    "Hi {{2}}, you left {{3}} item(s) in your cart at {{1}} (total {{4}}). Reply here and we will help you finish your order.",
			Example: &meta.TemplateExample{BodyText: [][]string{{"Your Store", "Ada", "2", "NGN 12,500.00"}}},
		}},
	},
}

// EnsureBiztikaTemplates creates the four Biztika utility templates on the
// store's WhatsApp Business Account when they do not exist yet. It logs and
// continues on failure: a template problem must never break signup or a
// normal in-window reply. Re-running it is safe. A template Meta refuses as
// a duplicate counts as already present.
func (s *Service) EnsureBiztikaTemplates(ctx context.Context, wabaID, accessToken string) {
	if s == nil || s.metaClient == nil || strings.TrimSpace(wabaID) == "" || strings.TrimSpace(accessToken) == "" {
		return
	}
	existing, err := s.metaClient.WABATemplates(ctx, wabaID, accessToken)
	exists := map[string]bool{}
	if err != nil {
		// The list failed. Try the creates anyway. Meta refuses a duplicate
		// without harm, and that refusal is treated as success below.
		s.logMetaTemplate("list templates failed", err, wabaID)
	} else {
		for _, t := range existing {
			exists[strings.ToLower(strings.TrimSpace(t.Name))+"|"+strings.ToLower(strings.TrimSpace(t.Language))] = true
		}
	}
	for _, tmpl := range biztikaTemplates {
		key := strings.ToLower(tmpl.Name) + "|" + strings.ToLower(tmpl.Language)
		if exists[key] {
			continue
		}
		if _, err := s.metaClient.CreateTemplate(ctx, wabaID, accessToken, tmpl); err != nil {
			if meta.IsTemplateAlreadyExists(err) {
				continue
			}
			s.logMetaTemplate("create template "+tmpl.Name+" failed", err, wabaID)
		}
	}
}

func (s *Service) logMetaTemplate(msg string, err error, wabaID string) {
	if s.logger != nil {
		s.logger.Warn(msg, "waba_id", wabaID, "error", err)
		return
	}
	slog.Default().Warn(msg, "waba_id", wabaID, "error", err)
}

// EnsureTemplatesForConnection runs EnsureBiztikaTemplates for a stored
// connection, loading and refreshing its token first. It is the retry path
// for connections made before auto-create existed, or whose first attempt
// failed. The hourly token refresher already visits every Meta connection;
// this entry point keeps the same token rules in one place.
func (s *Service) EnsureTemplatesForConnection(ctx context.Context, conn *models.ChannelConnection) {
	if s == nil || conn == nil || strings.TrimSpace(conn.BusinessAccountID) == "" {
		return
	}
	token := s.metaAccessToken(ctx, conn)
	if strings.TrimSpace(token) == "" {
		s.logMetaTemplate("load token for template ensure failed", fmt.Errorf("empty meta access token"), conn.BusinessAccountID)
		return
	}
	s.EnsureBiztikaTemplates(ctx, conn.BusinessAccountID, token)
}

// EnsureTemplatesForBusiness is a small exported helper for a future
// "retry templates" action. It stays unused until that UI exists.
func (s *Service) EnsureTemplatesForBusiness(ctx context.Context, businessID uuid.UUID) {
	conn, err := s.repository.ByBusinessAndProvider(ctx, businessID, ProviderMetaCloud)
	if err != nil || conn == nil {
		return
	}
	s.EnsureTemplatesForConnection(ctx, conn)
}

// EnsureTemplatesForAllConnections creates missing Biztika templates on
// every connected Meta account. The token maintenance loop calls it on the
// same cadence, so a store connected before auto-create existed, or whose
// first attempt failed, heals itself without a new signup. Connected,
// non-reconnect connections only. The list-then-create inside
// EnsureBiztikaTemplates makes repeat passes cheap after approval.
func (s *Service) EnsureTemplatesForAllConnections(ctx context.Context) {
	if s == nil || s.repository == nil {
		return
	}
	connections, err := s.repository.ListByProvider(ctx, ProviderMetaCloud)
	if err != nil {
		return
	}
	for i := range connections {
		conn := &connections[i]
		if conn.Status != models.ChannelConnectionStatusConnected {
			continue
		}
		metadata := metaConnMetadata(conn)
		if needsReconnect, _ := metadata["needs_reconnect"].(bool); needsReconnect {
			continue
		}
		s.EnsureTemplatesForConnection(ctx, conn)
	}
}

// biztikaTemplateStatuses lists the store templates on Meta and maps each
// Biztika template name to its review status. A name Meta does not return
// is MISSING. Any list failure returns MISSING for all four: the settings
// page must load even when Meta is down, and MISSING is the honest state
// ("we could not confirm it") rather than a false APPROVED.
func (s *Service) biztikaTemplateStatuses(ctx context.Context, conn *models.ChannelConnection) []MetaTemplateStatus {
	out := make([]MetaTemplateStatus, 0, len(biztikaTemplates))
	for _, tmpl := range biztikaTemplates {
		out = append(out, MetaTemplateStatus{Name: tmpl.Name, Status: "MISSING", Category: "UTILITY"})
	}
	if s == nil || s.metaClient == nil || conn == nil || strings.TrimSpace(conn.BusinessAccountID) == "" {
		return out
	}
	if conn.Status != models.ChannelConnectionStatusConnected {
		return out
	}
	metadata := metaConnMetadata(conn)
	if needsReconnect, _ := metadata["needs_reconnect"].(bool); needsReconnect {
		return out
	}
	token := s.metaAccessToken(ctx, conn)
	if strings.TrimSpace(token) == "" {
		return out
	}
	existing, err := s.metaClient.WABATemplates(ctx, conn.BusinessAccountID, token)
	if err != nil {
		s.logMetaTemplate("list templates for status failed", err, conn.BusinessAccountID)
		return out
	}
	byName := map[string]meta.TemplateInfo{}
	for _, info := range existing {
		byName[strings.ToLower(strings.TrimSpace(info.Name))] = info
	}
	for i, tmpl := range biztikaTemplates {
		if info, ok := byName[strings.ToLower(tmpl.Name)]; ok {
			status := strings.ToUpper(strings.TrimSpace(info.Status))
			if status == "" {
				status = "PENDING"
			}
			out[i].Status = status
			if cat := strings.TrimSpace(info.Category); cat != "" {
				out[i].Category = cat
			}
		}
	}
	return out
}

// logMetaTemplateSendBlocked writes the clear operator warning for a
// template send Meta refused because the template is not approved yet.
func (s *Service) logMetaTemplateSendBlocked(connection *models.ChannelConnection, templateName, recipient string, err error) {
	businessID := uuid.Nil
	wabaID := ""
	if connection != nil {
		businessID = connection.BusinessID
		wabaID = strings.TrimSpace(connection.BusinessAccountID)
	}
	msg := fmt.Sprintf("whatsapp template send blocked: template %q is not approved by Meta yet (pending review, rejected, or missing); customer received nothing. Check WhatsApp settings template status. recipient=%s waba_id=%s business_id=%s error=%v", strings.TrimSpace(templateName), recipient, wabaID, businessID.String(), err)
	if s.logger != nil {
		s.logger.Warn(msg)
		return
	}
	slog.Default().Warn(msg)
}

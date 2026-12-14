package deliveries

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Approved WhatsApp template names used for pings. The first three body
// variables are always: rider first name, order number, store name. The quick
// reply buttons (On my way / Delayed 10 min / Cannot make it) live in the
// approved template, not in the send request.
const (
	PingTemplateNewOrder = "rider_ping_new_order"
	PingTemplatePickup   = "rider_ping_pickup"
	PingTemplateWhere    = "rider_ping_where"
	PingTemplateCustom   = "rider_ping_custom"
)

// PingReplyButtons are the three taps a WhatsApp ping offers. "Cannot make it"
// is 14 characters, inside WhatsApp's 20 character button limit.
func PingReplyButtons(deliveryID uuid.UUID) []RiderButton {
	prefix := "rd:" + deliveryID.String() + ":"
	return []RiderButton{
		{ID: prefix + PingReplyOnMyWay, Title: "On my way"},
		{ID: prefix + PingReplyDelayed, Title: "Delayed 10 min"},
		{ID: prefix + PingReplyCannotMake, Title: "Cannot make it"},
	}
}

// PingText is the message the rider reads for each reason.
func PingText(reason, riderName, orderNumber, storeName, custom string) string {
	name := strings.TrimSpace(riderName)
	if name == "" {
		name = "there"
	} else {
		name = firstName(name)
	}
	order := strings.TrimSpace(orderNumber)
	if order == "" {
		order = "your delivery"
	}
	store := strings.TrimSpace(storeName)
	if store == "" {
		store = "the store"
	}
	switch reason {
	case PingReasonNewOrder:
		return fmt.Sprintf("Hi %s, order %s is ready for pickup at %s. Tap On my way when you start.", name, order, store)
	case PingReasonPickup:
		return fmt.Sprintf("Hi %s, this is a pickup reminder for order %s. The parcel is packed and waiting at %s.", name, order, store)
	case PingReasonWhereAreYou:
		return fmt.Sprintf("Hi %s, where are you with order %s? The customer is waiting. Tap a button or reply with your time.", name, order)
	default:
		if strings.TrimSpace(custom) != "" {
			return custom
		}
		return fmt.Sprintf("Hi %s, a message from %s about order %s.", name, store, order)
	}
}

// PingTemplateForReason maps a reason to its approved template name.
func PingTemplateForReason(reason string) string {
	switch reason {
	case PingReasonNewOrder:
		return PingTemplateNewOrder
	case PingReasonPickup:
		return PingTemplatePickup
	case PingReasonWhereAreYou:
		return PingTemplateWhere
	default:
		return PingTemplateCustom
	}
}

// SetVoiceCaller wires the automated call provider. A nil caller means calls
// are not configured.
func (s *Service) SetVoiceCaller(caller RiderCaller) { s.caller = caller }

// SetWalletCharger wires the wallet debit used for automated calls.
func (s *Service) SetWalletCharger(charger WalletCharger, priceMinor int64) {
	s.walletCharger = charger
	s.voicePriceMinor = priceMinor
}

// SendPing contacts a rider on WhatsApp or by automated call. It enforces the
// cooldown, permission to contact (assigned and verified rider), idempotency and
// the audit log. A failed send is stored, not thrown away, so the screen can
// offer the phone fallback.
func (s *Service) SendPing(ctx context.Context, businessID, deliveryID uuid.UUID, actor *uuid.UUID, in PingInput) (*PingView, error) {
	channel := strings.ToLower(strings.TrimSpace(in.Channel))
	if channel != PingChannelWhatsApp && channel != PingChannelCall {
		return nil, pingError(apperrors.Invalid, "ping_channel_invalid", "channel must be whatsapp or call")
	}
	reason := strings.ToLower(strings.TrimSpace(in.Reason))
	switch reason {
	case PingReasonNewOrder, PingReasonPickup, PingReasonWhereAreYou, PingReasonCustom:
	default:
		return nil, pingError(apperrors.Invalid, "ping_reason_invalid", "reason must be new_order, pickup_reminder, where_are_you or custom")
	}
	message := strings.TrimSpace(in.Message)
	if reason == PingReasonCustom && message == "" {
		return nil, pingError(apperrors.Invalid, "ping_message_required", "write the message you want to send")
	}
	if len(message) > 320 {
		return nil, pingError(apperrors.Invalid, "ping_message_too_long", "the message must be 320 characters or fewer")
	}

	delivery, err := s.repo.Get(ctx, businessID, deliveryID)
	if err != nil {
		return nil, pingError(apperrors.NotFound, "delivery_not_found", "delivery not found")
	}
	if isClosedDelivery(delivery.Status) {
		return nil, pingError(apperrors.Conflict, "delivery_closed",
			fmt.Sprintf("this delivery is already %s", delivery.Status))
	}
	if delivery.RiderID == nil || strings.TrimSpace(delivery.RiderPhone) == "" {
		return nil, pingError(apperrors.Conflict, "rider_missing", "assign a rider with a phone number first")
	}
	rider, err := s.repo.riderRow(ctx, businessID, *delivery.RiderID)
	if err != nil || rider == nil {
		return nil, pingError(apperrors.Conflict, "rider_missing", "the rider on this delivery no longer exists")
	}
	if !rider.IsActive || rider.VerifiedAt == nil {
		return nil, pingError(apperrors.Conflict, "rider_unverified",
			fmt.Sprintf("%s has not joined this store on WhatsApp yet, so the chat cannot reach them", firstName(rider.Name)))
	}

	key := strings.TrimSpace(in.IdempotencyKey)
	if key != "" {
		existing, err := s.repo.pingByKey(ctx, businessID, key)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return s.view(ctx, businessID, existing), nil
		}
	}

	// Only a message that reached the rider starts the cooldown. After a failed
	// send the store can retry or call the rider straight away.
	last, err := s.repo.lastReachedPing(ctx, businessID, deliveryID)
	if err != nil {
		return nil, err
	}
	if last != nil {
		if left := pingCooldown - time.Since(last.CreatedAt); left > 0 {
			return nil, pingError(apperrors.Conflict, "ping_cooldown",
				fmt.Sprintf("wait %s before you contact this rider again", humanDuration(left)))
		}
	}

	store, err := s.repo.businessDisplayName(ctx, businessID)
	if err != nil {
		store = ""
	}
	text := PingText(reason, rider.Name, delivery.OrderNumber, store, message)
	ping := &DeliveryPing{
		BusinessID:     businessID,
		DeliveryID:     deliveryID,
		RiderID:        delivery.RiderID,
		Channel:        channel,
		Reason:         reason,
		Message:        text,
		Template:       PingTemplateForReason(reason),
		Status:         PingStatusQueued,
		IdempotencyKey: key,
		CreatedBy:      actor,
	}
	if channel == PingChannelCall {
		ping.Template = ""
	}
	if err := s.repo.createPing(ctx, ping); err != nil {
		// A concurrent double tap can win the unique index. Return that ping.
		if key != "" {
			if existing, findErr := s.repo.pingByKey(ctx, businessID, key); findErr == nil && existing != nil {
				return s.view(ctx, businessID, existing), nil
			}
		}
		return nil, err
	}

	if channel == PingChannelWhatsApp {
		s.sendWhatsAppPing(ctx, ping, businessID, rider, delivery, store, text)
	} else {
		s.placeCallPing(ctx, ping, businessID, rider, delivery)
	}
	s.auditPing(ctx, delivery, ping, actor, rider.Name)

	refreshed := pingByID(ctx, s.repo, ping.ID)
	if refreshed == nil {
		return s.view(ctx, businessID, ping), nil
	}
	return s.view(ctx, businessID, refreshed), nil
}

// sendWhatsAppPing tries the in-window button message first, then the approved
// template. Either way the provider id is stored so status receipts land.
func (s *Service) sendWhatsAppPing(ctx context.Context, ping *DeliveryPing, businessID uuid.UUID, rider *riderIntakeRow, delivery *Delivery, store, text string) {
	now := time.Now().UTC()
	fail := func(reason string) {
		ping.Status = PingStatusFailed
		ping.Error = reason
		ping.FailedAt = &now
		_ = s.repo.updatePing(ctx, ping.ID, map[string]any{
			"status": PingStatusFailed, "error": reason, "failed_at": now,
		})
	}
	if s.messenger == nil || !s.messenger.RiderMessagingReady(ctx, businessID) {
		fail("connect a WhatsApp number for this store first")
		return
	}
	buttons := PingReplyButtons(delivery.ID)
	providerID, err := s.messenger.SendRiderMessage(ctx, businessID, rider.Phone, text, buttons)
	if errors.Is(err, ErrRiderWindowClosed) {
		// Outside the 24 hour window only an approved template is allowed.
		providerID, err = s.messenger.SendRiderTemplate(ctx, businessID, rider.Phone, ping.Template, []string{
			firstName(rider.Name), delivery.OrderNumber, store,
		})
	}
	if err != nil {
		fmt.Println("sendWhatsAppPing failed:", err)
		fail(err.Error())
		return
	}
	ping.Status = PingStatusSent
	ping.Provider = "whatsapp"
	ping.ProviderMessageID = providerID
	ping.SentAt = &now
	_ = s.repo.updatePing(ctx, ping.ID, map[string]any{
		"status": PingStatusSent, "provider": "whatsapp",
		"provider_message_id": providerID, "sent_at": now,
	})
}

// placeCallPing charges the wallet and starts an automated call. The call speaks
// a short numeric code because Termii's voice channel cannot read a sentence.
func (s *Service) placeCallPing(ctx context.Context, ping *DeliveryPing, businessID uuid.UUID, rider *riderIntakeRow, delivery *Delivery) {
	now := time.Now().UTC()
	fail := func(reason string) {
		ping.Status = PingStatusFailed
		ping.Error = reason
		ping.FailedAt = &now
		_ = s.repo.updatePing(ctx, ping.ID, map[string]any{
			"status": PingStatusFailed, "error": reason, "failed_at": now,
		})
	}
	if s.caller == nil || !s.caller.Available() {
		fail("automated calls are not set up. Use the phone link to call the rider.")
		return
	}
	// The code is the last four digits of the order number, so the rider hears
	// something they can repeat back to the store.
	code := callCode(delivery.OrderNumber)
	if s.walletCharger != nil && s.voicePriceMinor > 0 {
		reference := "voice:" + ping.ID.String()
		if err := s.walletCharger.ChargeVoiceCall(ctx, businessID, s.voicePriceMinor, reference, "Automated rider call"); err != nil {
			fail("the store wallet could not pay for this call: " + err.Error())
			return
		}
	}
	callID, err := s.caller.CallRider(ctx, rider.Phone, code)
	if err != nil {
		fail(err.Error())
		return
	}
	ping.Status = PingStatusSent
	ping.Provider = "termii"
	ping.ProviderCallID = callID
	ping.SentAt = &now
	_ = s.repo.updatePing(ctx, ping.ID, map[string]any{
		"status": PingStatusSent, "provider": "termii",
		"provider_call_id": callID, "sent_at": now,
	})
}

// Pings returns the contact history and the two computed facts the order screen
// needs: can the store ping now, and should it call instead.
func (s *Service) Pings(ctx context.Context, businessID, deliveryID uuid.UUID) (*PingHistory, error) {
	if _, err := s.repo.Get(ctx, businessID, deliveryID); err != nil {
		return nil, pingError(apperrors.NotFound, "delivery_not_found", "delivery not found")
	}
	rows, err := s.repo.pings(ctx, businessID, deliveryID, 20)
	if err != nil {
		return nil, err
	}
	history := &PingHistory{Items: []PingView{}}
	for i := range rows {
		history.Items = append(history.Items, *s.view(ctx, businessID, &rows[i]))
	}
	history.CanContact, history.BlockReason = s.contactBlock(ctx, businessID, deliveryID)
	// The cooldown follows the newest ping that reached the rider, so a failed
	// send leaves the control usable.
	if reached, err := s.repo.lastReachedPing(ctx, businessID, deliveryID); err == nil && reached != nil {
		if left := pingCooldown - time.Since(reached.CreatedAt); left > 0 {
			history.CooldownSeconds = int(left.Seconds()) + 1
		}
	}
	history.CanPing = history.CanContact && history.CooldownSeconds == 0
	history.SuggestCall = suggestCall(rows, time.Now().UTC())
	return history, nil
}

// RecordPingStatus applies a WhatsApp status receipt (sent, delivered, read or
// failed) to the ping that produced it.
func (s *Service) RecordPingStatus(ctx context.Context, providerMessageID, status, failure string) error {
	ping, err := s.repo.pingByProviderMessage(ctx, providerMessageID)
	if err != nil || ping == nil {
		return err
	}
	now := time.Now().UTC()
	fields := map[string]any{}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case PingStatusSent:
		// A receipt never downgrades progress that already happened.
		if ping.Status == PingStatusFailed {
			return nil
		}
		if ping.SentAt == nil {
			fields["sent_at"] = now
		}
		if ping.Status == PingStatusQueued {
			fields["status"] = PingStatusSent
		}
	case PingStatusDelivered:
		if ping.DeliveredAt == nil {
			fields["delivered_at"] = now
		}
		if ping.Status != PingStatusRead {
			fields["status"] = PingStatusDelivered
		}
	case PingStatusRead:
		if ping.ReadAt == nil {
			fields["read_at"] = now
		}
		fields["status"] = PingStatusRead
	case PingStatusFailed:
		if ping.Status == PingStatusRead {
			return nil
		}
		fields["status"] = PingStatusFailed
		fields["failed_at"] = now
		if strings.TrimSpace(failure) != "" {
			fields["error"] = strings.TrimSpace(failure)
		}
		// A failed send may not have stored a sent time; keep the send attempt
		// visible in the history.
		if ping.SentAt == nil {
			fields["sent_at"] = now
		}
	default:
		return nil
	}
	if err := s.repo.updatePing(ctx, ping.ID, fields); err != nil {
		return err
	}
	if strings.EqualFold(status, PingStatusFailed) {
		_ = s.repo.addDeliveryEvent(ctx, ping.BusinessID, ping.DeliveryID, "", "ping", "system", nil,
			"WhatsApp could not deliver the message to the rider.", "ping_failed", ping.RiderID)
	}
	return nil
}

// HandlePingReply applies a rider button tap to the delivery. It returns
// handled=false when the number is not a verified rider with an active job.
func (s *Service) HandlePingReply(ctx context.Context, businessID uuid.UUID, phone string, command RiderCommand) (bool, error) {
	if command != RiderCommandOnMyWay && command != RiderCommandDelayed && command != RiderCommandCannotMake {
		return false, nil
	}
	riders, err := s.repo.ridersByPhone(ctx, businessID, phone)
	if err != nil || len(riders) == 0 {
		return false, err
	}
	ids := make([]uuid.UUID, 0, len(riders))
	for _, rider := range riders {
		ids = append(ids, rider.ID)
	}
	delivery, err := s.repo.activeDeliveryForRider(ctx, businessID, ids)
	if err != nil || delivery == nil {
		return false, err
	}

	reply := string(command)
	now := time.Now().UTC()
	// The reply belongs to the most recent message the rider received, so the
	// screen shows the answer next to the message that asked for it.
	if last, err := s.repo.lastReachedPing(ctx, businessID, delivery.ID); err == nil && last != nil {
		_ = s.repo.updatePing(ctx, last.ID, map[string]any{"reply": reply, "replied_at": now})
	}

	riderID := delivery.RiderID
	switch command {
	case RiderCommandOnMyWay:
		// Accepting a job needs a package photo in the rider app. A tapped
		// reply often comes before that photo, so the tap is still recorded and
		// only moves the status when the photo already exists.
		if delivery.Status == StatusAssigned && strings.TrimSpace(delivery.PickupProofURL) != "" {
			_, err = s.repo.transition(ctx, businessID, delivery.ID, TransitionInput{
				Status: StatusAccepted, Note: "Rider tapped On my way.",
			}, nil, "rider", uuid.Nil)
		} else {
			err = s.repo.addDeliveryEvent(ctx, businessID, delivery.ID, delivery.Status, "ping", "rider", nil,
				"Rider tapped On my way.", "on_my_way", riderID)
		}
		if err != nil {
			return true, err
		}
		s.replyRider(ctx, businessID, phone, "Thank you. The store can see you are on the way.", nil)
		return true, nil

	case RiderCommandDelayed:
		// The status does not change; the store sees the note and decides.
		if err := s.repo.addDeliveryEvent(ctx, businessID, delivery.ID, delivery.Status, "ping", "rider", nil,
			"Rider tapped Delayed 10 min.", "delayed_10", riderID); err != nil {
			return true, err
		}
		s.replyRider(ctx, businessID, phone, "Noted. The store has been told you need about 10 more minutes.", nil)
		return true, nil

	default:
		// Cannot make it: the delivery becomes an issue the store must resolve.
		if delivery.Status == StatusAssigned || delivery.Status == StatusAccepted || delivery.Status == StatusArrived {
			_, err = s.repo.transition(ctx, businessID, delivery.ID, TransitionInput{
				Status: StatusFailed, Reason: "rider_cannot_make_it", Note: "Rider tapped Cannot make it.",
			}, nil, "rider", uuid.Nil)
		} else {
			err = s.repo.addDeliveryEvent(ctx, businessID, delivery.ID, delivery.Status, "ping", "rider", nil,
				"Rider tapped Cannot make it.", "rider_cannot_make_it", riderID)
		}
		if err != nil {
			return true, err
		}
		s.replyRider(ctx, businessID, phone, "The store has been told. Assign another rider in the Delivery Hub.", nil)
		return true, nil
	}
}

// pingError builds a typed error with a public message, because the API hides
// the raw cause of a conflict behind generic text.
func pingError(build func(error) error, code, message string) error {
	return apperrors.WithCode(build(fmt.Errorf("%s", message)), code, message)
}

// auditPing writes the staff-facing audit row for one ping.
func (s *Service) auditPing(ctx context.Context, delivery *Delivery, ping *DeliveryPing, actor *uuid.UUID, riderName string) {
	channel := "WhatsApp"
	if ping.Channel == PingChannelCall {
		channel = "an automated call"
	}
	note := fmt.Sprintf("Contacted %s on %s (%s).", strings.TrimSpace(riderName), channel, pingReasonLabel(ping.Reason))
	reason := ""
	if ping.Status == PingStatusFailed {
		note = note + " It failed: " + ping.Error
		reason = "ping_failed"
	}
	// The audit row is important but must not fail a sent message.
	_ = s.repo.addDeliveryEvent(ctx, delivery.BusinessID, delivery.ID, delivery.Status, "ping", "merchant", actor, note, reason, ping.RiderID)
}

// contactBlock explains whether the contact control can be used.
func (s *Service) contactBlock(ctx context.Context, businessID, deliveryID uuid.UUID) (bool, string) {
	delivery, err := s.repo.Get(ctx, businessID, deliveryID)
	if err != nil {
		return false, "delivery not found"
	}
	if isClosedDelivery(delivery.Status) {
		return false, "this delivery is finished"
	}
	if delivery.RiderID == nil || strings.TrimSpace(delivery.RiderPhone) == "" {
		return false, "assign a rider with a phone number first"
	}
	rider, err := s.repo.riderRow(ctx, businessID, *delivery.RiderID)
	if err != nil || rider == nil {
		return false, "the rider on this delivery no longer exists"
	}
	if !rider.IsActive || rider.VerifiedAt == nil {
		return false, "the rider has not joined this store on WhatsApp yet"
	}
	return true, ""
}

// view builds one ping row for the screen.
func (s *Service) view(ctx context.Context, businessID uuid.UUID, ping *DeliveryPing) *PingView {
	out := &PingView{DeliveryPing: *ping}
	if ping.RiderID != nil {
		if rider, err := s.repo.riderRow(ctx, businessID, *ping.RiderID); err == nil && rider != nil {
			out.RiderName = rider.Name
		}
	}
	// A failed ping never blocks the next attempt.
	if ping.Status != PingStatusFailed {
		left := pingCooldown - time.Since(ping.CreatedAt)
		if left > 0 {
			out.CooldownSeconds = int(left.Seconds()) + 1
		}
	}
	out.CanPing = out.CooldownSeconds == 0
	out.SuggestCall = suggestCall([]DeliveryPing{*ping}, time.Now().UTC())
	return out
}

// suggestCall reports whether a failed or long-unread WhatsApp ping means the
// store should phone the rider instead.
func suggestCall(rows []DeliveryPing, now time.Time) bool {
	for _, row := range rows {
		if row.Channel != PingChannelWhatsApp {
			continue
		}
		// A rider who answered is reachable, whatever the receipt says.
		if row.Reply != "" || row.ReadAt != nil {
			return false
		}
		if row.Status == PingStatusFailed {
			return true
		}
		if row.SentAt != nil && now.Sub(*row.SentAt) >= pingUnreadFallback {
			return true
		}
		return false
	}
	return false
}

// pingByID reloads one ping after the send, so the response matches the stored
// status.
func pingByID(ctx context.Context, repo *Repository, id uuid.UUID) *DeliveryPing {
	var ping DeliveryPing
	if err := repo.db.WithContext(ctx).Where("id = ?", id).First(&ping).Error; err != nil {
		return nil
	}
	return &ping
}

// isClosedDelivery reports a delivery that needs no contact anymore.
func isClosedDelivery(status string) bool {
	return status == StatusDelivered || status == StatusReturned || status == StatusCancelled
}

// humanDuration writes "1 min 20 s" for the cooldown message.
func humanDuration(d time.Duration) string {
	seconds := int(d.Seconds()) + 1
	if seconds >= 60 {
		return fmt.Sprintf("%d min %d s", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%d s", seconds)
}

// pingReasonLabel is the human name used in the audit note.
func pingReasonLabel(reason string) string {
	switch reason {
	case PingReasonNewOrder:
		return "new order"
	case PingReasonPickup:
		return "pickup reminder"
	case PingReasonWhereAreYou:
		return "where are you"
	default:
		return "custom message"
	}
}

// callCode takes four digits from the order number so the voice call has
// something numeric to read.
func callCode(orderNumber string) string {
	digits := digitsOnly.ReplaceAllString(orderNumber, "")
	if len(digits) >= 4 {
		return digits[len(digits)-4:]
	}
	for len(digits) < 4 {
		digits = "0" + digits
	}
	return digits
}

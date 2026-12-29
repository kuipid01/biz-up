package deliveries

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// SendRiderInvite sends the one-time opt-in message to a rider. A rider is
// eligible for orders only after they tap the button.
func (s *Service) SendRiderInvite(ctx context.Context, businessID, riderID uuid.UUID) (*RiderView, error) {
	rider, err := s.repo.riderRow(ctx, businessID, riderID)
	if err != nil {
		return nil, apperrors.NotFound(fmt.Errorf("rider not found"))
	}
	if strings.TrimSpace(rider.Phone) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("add a WhatsApp number for this rider first"))
	}
	if s.messenger == nil {
		return nil, apperrors.Conflict(fmt.Errorf("connect a WhatsApp number for this store first"))
	}
	storeName, err := s.repo.businessDisplayName(ctx, businessID)
	if err != nil {
		return nil, fmt.Errorf("load store name: %w", err)
	}
	buttonID := "rider:verify:" + businessID.String()
	text := RiderInviteText(rider.Name, storeName)
	if _, err := s.messenger.SendRiderMessage(
		ctx,
		businessID,
		rider.Phone,
		text,
		[]RiderButton{
			{ID: buttonID, Title: "Yes, I am " + firstName(rider.Name)},
		},
	); err != nil {

		if errors.Is(err, ErrRiderWindowClosed) {
			return nil, apperrors.Conflict(fmt.Errorf(
				"ask %s to send “Hi” to your WhatsApp number, then send the invite again",
				firstName(rider.Name),
			))
		}

		if errors.Is(err, whatsapp.ErrWhatsAppNotConnected) {
			return nil, apperrors.Conflict(fmt.Errorf(
				"connect a WhatsApp number for this store first",
			))
		}

		if errors.Is(err, whatsapp.ErrWhatsAppTokenExpired) {
			return nil, apperrors.Unauthorized(fmt.Errorf(
				"your WhatsApp connection has expired; reconnect your WhatsApp number to send invites",
			))
		}

		return nil, apperrors.Internal(fmt.Errorf(
			"could not send the invite: %w", err,
		))
	}
	if err := s.repo.markVerificationSent(ctx, businessID, riderID, time.Now().UTC()); err != nil {
		return nil, err
	}
	list, err := s.repo.Riders(ctx, businessID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == riderID {
			return &list[i], nil
		}
	}
	return nil, apperrors.NotFound(fmt.Errorf("rider not found"))
}

// AcceptRiderManually verifies one rider by hand. The store owner uses it
// when the rider agreed in person and no WhatsApp invite can be sent yet
// (for example before a WhatsApp number is connected). It sends no message.
// A rider who already tapped the invite is returned unchanged.
func (s *Service) AcceptRiderManually(ctx context.Context, businessID, riderID uuid.UUID) (*RiderView, error) {
	if _, err := s.repo.riderRow(ctx, businessID, riderID); err != nil {
		return nil, apperrors.NotFound(fmt.Errorf("rider not found"))
	}
	if _, err := s.repo.markRiderVerifiedByID(ctx, businessID, riderID, time.Now().UTC()); err != nil {
		return nil, err
	}
	list, err := s.repo.Riders(ctx, businessID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == riderID {
			return &list[i], nil
		}
	}
	return nil, apperrors.NotFound(fmt.Errorf("rider not found"))
}

// HandleRiderInbound handles a WhatsApp message that comes from a registered
// rider. It returns handled=false when the number is not a rider for this
// store, so the customer chat keeps working unchanged.
func (s *Service) HandleRiderInbound(ctx context.Context, businessID uuid.UUID, phone, text string) (bool, error) {
	riders, err := s.repo.ridersByPhone(ctx, businessID, phone)
	if err != nil {
		return false, err
	}
	if len(riders) == 0 {
		return false, nil
	}

	command := ParseRiderCommand(text)
	verified := false
	for _, rider := range riders {
		if rider.VerifiedAt != nil {
			verified = true
			break
		}
	}
	now := time.Now().UTC()

	// A tap on a contact-rider button belongs to the delivery the rider is on,
	// so it updates that delivery instead of the rider status.
	if command == RiderCommandOnMyWay || command == RiderCommandDelayed || command == RiderCommandCannotMake {
		if !verified {
			s.replyRider(ctx, businessID, phone, "Tap the invite button first so this store can send you jobs.", nil)
			return true, nil
		}
		handled, err := s.HandlePingReply(ctx, businessID, phone, command)
		if err != nil {
			return true, err
		}
		if !handled {
			s.replyRider(ctx, businessID, phone, "You have no active delivery with this store right now.", availabilityButtons())
		}
		return true, nil
	}

	switch command {
	case RiderCommandVerify:
		changed, err := s.repo.markRidersVerified(ctx, businessID, phone, now)
		if err != nil {
			return true, err
		}
		if changed == 0 {
			s.replyRider(ctx, businessID, phone, "You are already verified for this store. Send AVAILABLE or OFFLINE to set your status.", availabilityButtons())
			return true, nil
		}
		s.replyRider(ctx, businessID, phone, "Thank you. You are verified for this store. Send AVAILABLE when you can take jobs, or OFFLINE when you cannot.", availabilityButtons())
		return true, nil

	case RiderCommandAvailable, RiderCommandOffline:
		if !verified {
			s.replyRider(ctx, businessID, phone, "Tap the invite button first so this store can send you jobs.", nil)
			return true, nil
		}
		available := command == RiderCommandAvailable
		if _, err := s.repo.setRiderAvailabilityByPhone(ctx, businessID, phone, available, now); err != nil {
			return true, err
		}
		if available {
			s.replyRider(ctx, businessID, phone, "You are AVAILABLE. We will send jobs in this chat.", availabilityButtons())
		} else {
			s.replyRider(ctx, businessID, phone, "You are OFFLINE. No new jobs will come until you send AVAILABLE.", availabilityButtons())
		}
		return true, nil

	case RiderCommandHelp:
		s.replyRider(ctx, businessID, phone, "Send AVAILABLE or OFFLINE to change your status. A job arrives with an Accept button.", availabilityButtons())
		return true, nil
	}

	// A registered rider who writes something else still gets an answer, so the
	// message never falls into an empty inbox.
	if !verified {
		s.replyRider(ctx, businessID, phone, "Tap the invite button first so this store can send you jobs.", nil)
		return true, nil
	}
	s.replyRider(ctx, businessID, phone, "I can help with your status. Send AVAILABLE or OFFLINE. For anything else, contact the store.", availabilityButtons())
	return true, nil
}

// replyRider sends one short answer. A missing WhatsApp connection is logged by
// the caller and never blocks the message flow.
func (s *Service) replyRider(ctx context.Context, businessID uuid.UUID, phone, text string, buttons []RiderButton) {
	if s.messenger == nil {
		return
	}
	_, _ = s.messenger.SendRiderMessage(ctx, businessID, phone, text, buttons)
}

// availabilityButtons are the two status taps a rider gets in every reply.
func availabilityButtons() []RiderButton {
	return []RiderButton{
		{ID: "rider:available", Title: "Available"},
		{ID: "rider:offline", Title: "Offline"},
	}
}

// firstName keeps a button title inside WhatsApp's 20 character limit.
func firstName(name string) string {
	parts := strings.Fields(strings.TrimSpace(name))
	if len(parts) == 0 {
		return "me"
	}
	first := parts[0]
	if len(first) > 12 {
		first = first[:12]
	}
	return first
}

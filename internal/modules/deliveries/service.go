package deliveries

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Service struct {
	repo *Repository
	// messenger sends rider chat messages. It is nil until the server wires it,
	// and a nil messenger turns rider sends into a clear setup error.
	messenger RiderMessenger
	// caller places automated voice calls to riders. Nil means calls are off.
	caller RiderCaller
	// walletCharger debits the store wallet before an automated call.
	walletCharger WalletCharger
	// voicePriceMinor is the wallet charge for one automated call. Zero means
	// the platform absorbs the cost.
	voicePriceMinor int64
	// orderSettler marks an order paid when cash is collected. Nil turns the
	// cash step into a clear setup error.
	orderSettler orderSettler
	// customerNotifier posts automatic delivery status messages into the
	// customer's WhatsApp conversation. Nil means no automatic messages.
	customerNotifier CustomerNotifier
}

func NewService(repo *Repository) *Service { return &Service{repo: repo} }

// SetMessenger wires the rider messenger. Tests pass the stub, the server
// passes the WhatsApp adapter.
func (s *Service) SetMessenger(messenger RiderMessenger) { s.messenger = messenger }

func (s *Service) List(ctx context.Context, businessID uuid.UUID, f ListFilter) (Page, error) {
	return s.repo.List(ctx, businessID, f)
}
func (s *Service) Get(ctx context.Context, businessID, id uuid.UUID) (*Delivery, error) {
	return s.repo.Get(ctx, businessID, id)
}
func (s *Service) OrderDelivery(ctx context.Context, businessID, orderID uuid.UUID) (*Delivery, error) {
	return s.repo.GetForOrder(ctx, businessID, orderID)
}
func (s *Service) UpdateFeeForOrder(ctx context.Context, businessID, orderID uuid.UUID, feeMinor int64) error {
	return s.repo.UpdateFeeForOrder(ctx, businessID, orderID, feeMinor)
}
func (s *Service) Riders(ctx context.Context, businessID uuid.UUID) ([]RiderView, error) {
	return s.repo.Riders(ctx, businessID)
}
func (s *Service) Overview(ctx context.Context, businessID uuid.UUID) (Overview, error) {
	return s.repo.Overview(ctx, businessID, time.Now())
}
func (s *Service) Candidates(ctx context.Context, businessID uuid.UUID, limit, offset int) ([]Candidate, int64, error) {
	return s.repo.Candidates(ctx, businessID, limit, offset)
}

func (s *Service) Create(ctx context.Context, businessID uuid.UUID, actor *uuid.UUID, in CreateDeliveryInput) (*Delivery, error) {
	if in.OrderID == uuid.Nil || in.AddressID == uuid.Nil {
		return nil, fmt.Errorf("order and a saved customer address are required")
	}
	if in.FeeMinor < 0 {
		return nil, fmt.Errorf("delivery fee cannot be negative")
	}
	// Carry the quoted distance when the caller has it, so history and the
	// Hub dashboard can show how far the delivery travelled.
	distance := in.DistanceKM
	if distance < 0 {
		distance = 0
	}
	d := &Delivery{BusinessID: businessID, OrderID: in.OrderID, AddressID: in.AddressID, FeeMinor: in.FeeMinor, DistanceKM: distance}
	if err := s.repo.Create(ctx, d, actor, strings.TrimSpace(in.Note)); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate key") || strings.Contains(strings.ToLower(err.Error()), "uq_order_deliveries_order") {
			return nil, errDuplicateDelivery
		}
		return nil, err
	}
	return s.repo.Get(ctx, businessID, d.ID)
}
func (s *Service) Assign(ctx context.Context, businessID, deliveryID, riderID uuid.UUID, actor *uuid.UUID, note string) (*Delivery, error) {
	if riderID == uuid.Nil || actor == nil || *actor == uuid.Nil {
		return nil, fmt.Errorf("rider and signed-in actor are required")
	}
	delivery, err := s.repo.Assign(ctx, businessID, deliveryID, riderID, *actor, strings.TrimSpace(note))
	if err == nil && delivery != nil {
		s.notifyCustomer(ctx, delivery)
	}
	return delivery, err
}

// AssignOrder is the merchant-facing bridge from an order detail page. It
// creates the delivery from the order's saved address when needed and uses the
// delivery fee already recorded on the order, so the customer total and rider
// payout never drift apart.
func (s *Service) AssignOrder(ctx context.Context, businessID, orderID, riderID uuid.UUID, actor *uuid.UUID, note string) (*Delivery, error) {
	if riderID == uuid.Nil || actor == nil || *actor == uuid.Nil {
		return nil, fmt.Errorf("rider and signed-in actor are required")
	}
	delivery, err := s.repo.AssignForOrder(ctx, businessID, orderID, riderID, 0, actor, strings.TrimSpace(note))
	if err == nil && delivery != nil {
		s.notifyCustomer(ctx, delivery)
	}
	return delivery, err
}

func (s *Service) SetRiderPhoto(ctx context.Context, businessID, riderID uuid.UUID, photoURL string) error {
	photoURL = strings.TrimSpace(photoURL)
	if photoURL == "" {
		return apperrors.Invalid(fmt.Errorf("rider photo is required"))
	}
	if len(photoURL) > 2048 || (!strings.HasPrefix(photoURL, "https://") && !strings.HasPrefix(photoURL, "http://")) {
		return apperrors.Invalid(fmt.Errorf("rider photo must be a valid image URL"))
	}
	return s.repo.SetRiderPhoto(ctx, businessID, riderID, photoURL)
}

func (s *Service) SetRiderProof(ctx context.Context, identity *RiderIdentity, deliveryID uuid.UUID, kind, proofURL, note string) (*Delivery, error) {
	if identity == nil || identity.Session == nil {
		return nil, apperrors.Unauthenticated(nil)
	}
	return s.repo.SetRiderProof(ctx, identity.Session.BusinessID, identity.Session.RiderID, deliveryID, normalizeProofKind(kind), strings.TrimSpace(proofURL), strings.TrimSpace(note))
}

func (s *Service) SetMerchantProof(ctx context.Context, businessID, deliveryID uuid.UUID, actor *uuid.UUID, kind, proofURL, note string) (*Delivery, error) {
	if actor == nil || *actor == uuid.Nil {
		return nil, fmt.Errorf("signed-in actor is required")
	}
	return s.repo.SetMerchantProof(ctx, businessID, deliveryID, *actor, normalizeProofKind(kind), strings.TrimSpace(proofURL), strings.TrimSpace(note))
}

func normalizeProofKind(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}
func (s *Service) Transition(ctx context.Context, businessID, deliveryID uuid.UUID, actor *uuid.UUID, in TransitionInput) (*Delivery, error) {
	in.Status = strings.TrimSpace(strings.ToLower(in.Status))
	if !knownStatus(in.Status) {
		return nil, fmt.Errorf("unknown delivery status")
	}
	if actor == nil || *actor == uuid.Nil {
		return nil, fmt.Errorf("signed-in actor is required")
	}
	delivery, err := s.repo.Transition(ctx, businessID, deliveryID, *actor, in)
	if err == nil && delivery != nil {
		s.notifyCustomer(ctx, delivery)
	}
	return delivery, err
}
func knownStatus(status string) bool {
	switch status {
	case StatusAccepted, StatusArrived, StatusPickedUp, StatusInTransit, StatusDelivered, StatusFailed, StatusReturned, StatusCancelled:
		return true
	}
	return false
}
func (s *Service) DeleteRider(ctx context.Context, businessID, riderID uuid.UUID, actor *uuid.UUID) error {
	if actor == nil || *actor == uuid.Nil {
		return fmt.Errorf("signed-in actor is required")
	}
	return s.repo.DeleteRider(ctx, businessID, riderID, *actor)
}

func httpCode(err error) int {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return 404
	case errors.Is(err, errDuplicateDelivery), errors.Is(err, errRiderUnavailable), errors.Is(err, errInvalidTransition), errors.Is(err, errConflict):
		return 409
	case errors.Is(err, errProofRequired), errors.Is(err, errPickupProofRequired), errors.Is(err, errDeliveryProofRequired), errors.Is(err, errProofInactive):
		return 409
	case errors.Is(err, errProofKind):
		return 400
	// A rider who is not ready for jobs is a failed precondition, not a server
	// fault, so the store gets the reason instead of a generic 500.
	case errors.Is(err, errRiderPhotoRequired), errors.Is(err, errRiderNotVerified):
		return 422
	case errors.Is(err, errMissingAddress):
		return 422
	case errors.Is(err, errIssueReasonRequired), errors.Is(err, errNotCashOnDelivery), errors.Is(err, errCashAmountMismatch):
		return 400
	case errors.Is(err, errTrackingEmpty), errors.Is(err, errTrackingCoordinates), errors.Is(err, errTrackingAccuracy), errors.Is(err, errTrackingETA):
		return 400
	case errors.Is(err, errTrackingInactive):
		return 409
	case errors.Is(err, errCashAlreadyRecorded), errors.Is(err, errOrderAlreadyPaid), errors.Is(err, errNoRiderAssigned):
		return 409
	case errors.Is(err, errNotYourDelivery):
		return 403
	default:
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "required") || strings.Contains(msg, "unknown delivery status") || strings.Contains(msg, "negative") {
			return 400
		}
		return 500
	}
}

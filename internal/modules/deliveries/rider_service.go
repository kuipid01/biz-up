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

const (
	riderAccessTTL  = 7 * 24 * time.Hour
	riderSessionTTL = 12 * time.Hour
)

type RiderIdentity struct {
	Session  *RiderSession
	Rider    *RiderProfile
	Business *RiderBusiness
}

func (s *Service) CreateRiderAccessLink(ctx context.Context, businessID, riderID uuid.UUID, actor *uuid.UUID) (*RiderAccessLink, error) {
	if actor == nil || *actor == uuid.Nil {
		return nil, fmt.Errorf("signed-in actor is required")
	}
	if _, _, err := s.repo.RiderContext(ctx, businessID, riderID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("rider not found"))
		}
		return nil, err
	}
	token, err := newRiderToken()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if err := s.repo.RevokeRiderAccess(ctx, businessID, riderID, now); err != nil {
		return nil, err
	}
	grant := &RiderAccessGrant{
		BusinessID: businessID, RiderID: riderID, TokenHash: hashRiderToken(token),
		ExpiresAt: now.Add(riderAccessTTL), CreatedByUserID: actor,
	}
	if err := s.repo.CreateRiderAccessGrant(ctx, grant); err != nil {
		return nil, err
	}
	return &RiderAccessLink{Token: token, Path: "/rider/" + token, ExpiresAt: grant.ExpiresAt}, nil
}

func (s *Service) RevokeRiderAccess(ctx context.Context, businessID, riderID uuid.UUID) error {
	if _, _, err := s.repo.RiderContext(ctx, businessID, riderID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperrors.NotFound(fmt.Errorf("rider not found"))
		}
		return err
	}
	return s.repo.RevokeRiderAccess(ctx, businessID, riderID, time.Now().UTC())
}

func (s *Service) ExchangeRiderAccess(ctx context.Context, token string) (string, *RiderApp, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "rider_link_invalid", "This rider link is not valid. Ask the business for a new one.")
	}
	grant, err := s.repo.GetRiderAccessGrantByHash(ctx, hashRiderToken(token))
	if err != nil {
		return "", nil, err
	}
	now := time.Now().UTC()
	if grant == nil || grant.RevokedAt != nil {
		return "", nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "rider_link_invalid", "This rider link is no longer valid. Ask the business for a new one.")
	}
	if !grant.ExpiresAt.After(now) {
		return "", nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "rider_link_expired", "This rider link has expired. Ask the business for a new one.")
	}
	rider, business, err := s.repo.RiderContext(ctx, grant.BusinessID, grant.RiderID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "rider_unavailable", "This rider is no longer active. Ask the business for help.")
		}
		return "", nil, err
	}
	sessionToken, err := newRiderToken()
	if err != nil {
		return "", nil, err
	}
	expiresAt := now.Add(riderSessionTTL)
	if grant.ExpiresAt.Before(expiresAt) {
		expiresAt = grant.ExpiresAt
	}
	session := &RiderSession{
		AccessGrantID: grant.ID, BusinessID: grant.BusinessID, RiderID: grant.RiderID,
		TokenHash: hashRiderToken(sessionToken), ExpiresAt: expiresAt, LastSeenAt: now,
	}
	if err := s.repo.CreateRiderSession(ctx, session); err != nil {
		return "", nil, err
	}
	_ = s.repo.TouchRiderAccessGrant(ctx, grant.ID, now)
	app, err := s.riderApp(ctx, session, rider, business)
	if err != nil {
		return "", nil, err
	}
	return sessionToken, app, nil
}

func (s *Service) AuthenticateRider(ctx context.Context, rawToken string) (*RiderIdentity, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "rider_session_required", "Sign in with your rider link to continue.")
	}
	session, err := s.repo.GetRiderSessionByHash(ctx, hashRiderToken(strings.TrimSpace(rawToken)))
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if session == nil || session.RevokedAt != nil || !session.ExpiresAt.After(now) {
		return nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "rider_session_expired", "Your rider session has ended. Sign in with your rider link again.")
	}
	grant, err := s.repo.GetRiderAccessGrant(ctx, session.BusinessID, session.RiderID, session.AccessGrantID)
	if err != nil {
		return nil, err
	}
	if grant == nil || grant.RevokedAt != nil || !grant.ExpiresAt.After(now) {
		_ = s.repo.RevokeRiderSession(ctx, session.ID, now)
		return nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "rider_access_revoked", "Access to the rider app has ended. Ask the business for a new link.")
	}
	rider, business, err := s.repo.RiderContext(ctx, session.BusinessID, session.RiderID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			_ = s.repo.RevokeRiderSession(ctx, session.ID, now)
			return nil, apperrors.WithCode(apperrors.Unauthenticated(nil), "rider_unavailable", "This rider is no longer active. Ask the business for help.")
		}
		return nil, err
	}
	_ = s.repo.TouchRiderSession(ctx, session.ID, now)
	return &RiderIdentity{Session: session, Rider: rider, Business: business}, nil
}

func (s *Service) RiderApp(ctx context.Context, identity *RiderIdentity) (*RiderApp, error) {
	if identity == nil || identity.Session == nil || identity.Rider == nil || identity.Business == nil {
		return nil, apperrors.Unauthenticated(nil)
	}
	return s.riderApp(ctx, identity.Session, identity.Rider, identity.Business)
}

func (s *Service) riderApp(ctx context.Context, session *RiderSession, rider *RiderProfile, business *RiderBusiness) (*RiderApp, error) {
	list, err := s.repo.RiderDeliveries(ctx, session.BusinessID, session.RiderID)
	if err != nil {
		return nil, err
	}
	return &RiderApp{SessionExpiresAt: session.ExpiresAt, Rider: *rider, Business: *business, Deliveries: list}, nil
}

func (s *Service) LogoutRider(ctx context.Context, identity *RiderIdentity) error {
	if identity == nil || identity.Session == nil {
		return nil
	}
	return s.repo.RevokeRiderSession(ctx, identity.Session.ID, time.Now().UTC())
}

func (s *Service) UpdateRiderTracking(ctx context.Context, identity *RiderIdentity, deliveryID uuid.UUID, in RiderTrackingInput) (*Delivery, error) {
	if identity == nil || identity.Session == nil {
		return nil, apperrors.Unauthenticated(nil)
	}
	return s.repo.UpdateRiderTracking(ctx, identity.Session.BusinessID, identity.Session.RiderID, deliveryID, in)
}

func (s *Service) RiderTransition(ctx context.Context, identity *RiderIdentity, deliveryID uuid.UUID, in TransitionInput) (*Delivery, error) {
	if identity == nil || identity.Session == nil {
		return nil, apperrors.Unauthenticated(nil)
	}
	in.Status = strings.TrimSpace(strings.ToLower(in.Status))
	if !knownStatus(in.Status) {
		return nil, fmt.Errorf("unknown delivery status")
	}
	delivery, err := s.repo.RiderTransition(ctx, identity.Session.BusinessID, identity.Session.RiderID, deliveryID, in)
	if err == nil && delivery != nil {
		s.notifyCustomer(ctx, delivery)
	}
	return delivery, err
}

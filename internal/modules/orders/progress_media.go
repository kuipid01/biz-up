package orders

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Progress media kinds shown on the customer order page. Anything else is
// refused, so a caller cannot store an arbitrary file type as progress.
const (
	ProgressMediaImage = "image"
	ProgressMediaVideo = "video"
)

// OrderProgressMedia is one store progress photo or video on an order. The
// file is uploaded first through the normal media upload; this row only keeps
// its URL, so the customer page can show it without a new upload path.
type OrderProgressMedia struct {
	ID         uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID uuid.UUID `gorm:"type:uuid;not null;index" json:"business_id"`
	OrderID    uuid.UUID `gorm:"type:uuid;not null;index" json:"order_id"`
	Kind       string    `gorm:"type:varchar(16);not null;default:'image'" json:"kind"`
	URL        string    `gorm:"type:text;not null" json:"url"`
	Caption    string    `gorm:"type:varchar(255);not null;default:''" json:"caption,omitempty"`
	CreatedAt  time.Time `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt  time.Time `gorm:"not null;default:now()" json:"updated_at"`
}

// TableName returns the progress media table name.
func (OrderProgressMedia) TableName() string { return "order_progress_media" }

// AddProgressMediaInput is the validated shape of one progress post. The URL
// comes from an earlier media upload for this business.
type AddProgressMediaInput struct {
	Kind    string
	URL     string
	Caption string
}

// AddProgressMedia stores one progress photo or video on an order after
// checking the order belongs to the business. MVP rules keep the page safe:
// only image or video, only an http(s) URL, caption capped at 255 chars.
// Afterwards the customer is messaged once with the order-page link (the
// file itself stays on the page). The notification is best-effort: a failed
// send is logged, never fails the post.
func (s *Service) AddProgressMedia(ctx context.Context, businessID, orderID uuid.UUID, in AddProgressMediaInput) (*OrderProgressMedia, error) {
	if businessID == uuid.Nil || orderID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id and order_id are required"))
	}
	if _, err := s.GetOrder(ctx, businessID, orderID); err != nil {
		return nil, err
	}
	kind, url, caption, verr := validateProgressMedia(in)
	if verr != nil {
		return nil, verr
	}
	row := &OrderProgressMedia{
		ID: uuid.New(), BusinessID: businessID, OrderID: orderID,
		Kind: kind, URL: url, Caption: caption,
	}
	if err := s.repo.CreateProgressMedia(ctx, row); err != nil {
		return nil, err
	}
	// The media lives on the customer order page; the customer gets one
	// server-composed WhatsApp message with the page link. A failed message
	// must not fail the post: the media is already stored and the store can
	// see it in the dashboard.
	if s.progressNotifier != nil {
		if err := s.progressNotifier.NotifyProgressMedia(ctx, businessID, orderID, row.ID, row.Kind, row.Caption); err != nil {
			slog.Default().Warn("progress media stored but customer message failed", "order_id", orderID.String(), "media_id", row.ID.String(), "error", err)
		}
	}
	return row, nil
}

// validateProgressMedia checks the MVP posting rules and returns the cleaned
// kind, URL and caption. It is kept separate so the rules can be tested
// without a database.
func validateProgressMedia(in AddProgressMediaInput) (string, string, string, error) {
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind != ProgressMediaImage && kind != ProgressMediaVideo {
		return "", "", "", apperrors.Invalid(fmt.Errorf("kind must be image or video"))
	}
	url := strings.TrimSpace(in.URL)
	if url == "" {
		return "", "", "", apperrors.Invalid(fmt.Errorf("url is required"))
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return "", "", "", apperrors.Invalid(fmt.Errorf("url must be an http(s) link"))
	}
	caption := strings.TrimSpace(in.Caption)
	if len(caption) > 255 {
		return "", "", "", apperrors.Invalid(fmt.Errorf("caption must be at most 255 characters"))
	}
	return kind, url, caption, nil
}

// ListProgressMedia returns the progress media on one order, oldest first.
func (s *Service) ListProgressMedia(ctx context.Context, businessID, orderID uuid.UUID) ([]OrderProgressMedia, error) {
	if businessID == uuid.Nil || orderID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id and order_id are required"))
	}
	if _, err := s.GetOrder(ctx, businessID, orderID); err != nil {
		return nil, err
	}
	return s.repo.ListProgressMedia(ctx, businessID, orderID)
}

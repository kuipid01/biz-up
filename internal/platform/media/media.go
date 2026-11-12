package media

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// Kind identifies the Cloudinary resource type and upload constraints.
type Kind string

const (
	Image Kind = "image"
	Video Kind = "video"
)

// ValidateKind rejects values that are not supported upload kinds.
func ValidateKind(kind Kind) error {
	if kind != Image && kind != Video {
		return fmt.Errorf("unsupported media kind %q", kind)
	}
	return nil
}

// Store persists public product media and returns its public URL.
type Store interface {
	Upload(
		ctx context.Context,
		businessID uuid.UUID,
		kind Kind,
		data []byte,
		contentType string,
		extension string,
	) (string, error)
}

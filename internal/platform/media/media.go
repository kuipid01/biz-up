package media

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// Kind identifies the Cloudinary resource type and upload constraints.
type Kind string

const (
	Image    Kind = "image"
	Video    Kind = "video"
	Audio    Kind = "audio"
	Document Kind = "document"
	Sticker  Kind = "sticker"
	Raw      Kind = "raw"
)

// ValidateKind rejects values that are not supported upload kinds.
func ValidateKind(kind Kind) error {
	switch kind {
	case Image, Video, Audio, Document, Sticker, Raw:
		return nil
	default:
		return fmt.Errorf("unsupported media kind %q", kind)
	}
}

// Deleter removes stored media again, used to clean up assets that were
// uploaded but never attached to a product. Stores that cannot delete simply do
// not implement it.
type Deleter interface {
	Delete(ctx context.Context, publicURL string) error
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

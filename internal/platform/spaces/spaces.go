package spaces

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/media"
)

// Config describes a DigitalOcean Spaces bucket and its public URL.
type Config struct {
	Key         string
	Secret      string
	Region      string
	Bucket      string
	Endpoint    string
	CDNEndpoint string
	Prefix      string
}

// Store uploads public catalogue images to a DigitalOcean Spaces bucket.
type Store struct {
	client     *s3.Client
	bucket     string
	prefix     string
	publicBase string
}

// New returns nil when Spaces is not configured, so image uploads can be
// disabled without preventing the API from starting.
func New(cfg Config) (*Store, error) {
	configured := cfg.Key != "" || cfg.Secret != "" || cfg.Bucket != "" || cfg.Region != ""
	if !configured {
		return nil, nil
	}
	if cfg.Key == "" || cfg.Secret == "" || cfg.Bucket == "" || cfg.Region == "" {
		return nil, fmt.Errorf("DO_SPACES_KEY, DO_SPACES_SECRET, DO_SPACES_REGION, and DO_SPACES_BUCKET must all be set")
	}

	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = fmt.Sprintf("https://%s.digitaloceanspaces.com", cfg.Region)
	}
	endpoint = strings.TrimRight(endpoint, "/")
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = "https://" + endpoint
	}

	publicBase := strings.TrimRight(strings.TrimSpace(cfg.CDNEndpoint), "/")
	if publicBase == "" {
		publicBase = fmt.Sprintf("https://%s.%s.digitaloceanspaces.com", cfg.Bucket, cfg.Region)
	}
	if !strings.HasPrefix(publicBase, "http://") && !strings.HasPrefix(publicBase, "https://") {
		publicBase = "https://" + publicBase
	}

	client := s3.New(s3.Options{
		Region:       cfg.Region,
		Credentials:  credentials.NewStaticCredentialsProvider(cfg.Key, cfg.Secret, ""),
		BaseEndpoint: aws.String(endpoint),
	})

	return &Store{
		client:     client,
		bucket:     cfg.Bucket,
		prefix:     strings.Trim(cfg.Prefix, "/"),
		publicBase: publicBase,
	}, nil
}

// Upload stores media bytes under a business-scoped key and returns the public
// URL. Objects are immutable and cached for a year. Spaces remains available as
// a legacy fallback when Cloudinary is not configured.
// Delete removes an object by its public URL, refusing URLs from another bucket
// or outside this store's prefix.
func (store *Store) Delete(ctx context.Context, publicURL string) error {
	publicBase := strings.TrimRight(store.publicBase, "/")
	key := strings.TrimPrefix(strings.TrimSpace(publicURL), publicBase+"/")
	if key == "" || key == publicURL {
		return fmt.Errorf("media URL is outside this bucket")
	}
	if store.prefix != "" && !strings.HasPrefix(key, store.prefix+"/") {
		return fmt.Errorf("media URL is outside this store's prefix")
	}
	if _, err := store.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(store.bucket),
		Key:    aws.String(key),
	}); err != nil {
		return fmt.Errorf("delete media from spaces: %w", err)
	}
	return nil
}

func (store *Store) Upload(
	ctx context.Context,
	businessID uuid.UUID,
	kind media.Kind,
	data []byte,
	contentType string,
	extension string,
) (string, error) {
	if err := media.ValidateKind(kind); err != nil {
		return "", err
	}
	key := fmt.Sprintf("businesses/%s/products/%s%s", businessID, uuid.NewString(), extension)
	if store.prefix != "" {
		key = store.prefix + "/" + key
	}

	_, err := store.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:       aws.String(store.bucket),
		Key:          aws.String(key),
		Body:         bytes.NewReader(data),
		ContentType:  aws.String(contentType),
		CacheControl: aws.String("public, max-age=31536000, immutable"),
		ACL:          types.ObjectCannedACLPublicRead,
	})
	if err != nil {
		return "", fmt.Errorf("upload media to spaces: %w", err)
	}
	return store.publicBase + "/" + key, nil
}

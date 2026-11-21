package media

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// LocalStore is a development fallback for rider photos and delivery proof
// when no hosted media provider is configured. Files are public and intended
// to live on the same persistent volume as the API.
type LocalStore struct {
	dir     string
	baseURL string
}

func NewLocal(dir, baseURL string) (*LocalStore, error) {
	dir = strings.TrimSpace(dir)
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if dir == "" {
		return nil, fmt.Errorf("local media directory is required")
	}
	if baseURL == "" {
		return nil, fmt.Errorf("local media base URL is required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create local media directory: %w", err)
	}
	return &LocalStore{dir: dir, baseURL: baseURL}, nil
}

func (s *LocalStore) Upload(_ context.Context, _ uuid.UUID, _ Kind, data []byte, _ string, extension string) (string, error) {
	extension = strings.ToLower(strings.TrimSpace(extension))
	if extension == "" || !strings.HasPrefix(extension, ".") || strings.ContainsAny(extension, "/\\") || strings.Contains(extension, "..") {
		extension = ".jpg"
	}
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate local media name: %w", err)
	}
	name := hex.EncodeToString(buffer) + extension
	if err := os.WriteFile(filepath.Join(s.dir, name), data, 0o644); err != nil {
		return "", fmt.Errorf("write local media: %w", err)
	}
	return s.baseURL + "/" + name, nil
}

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

// FileStore persists original merchant uploads outside PostgreSQL.
type FileStore interface {
	Save(context.Context, []byte) (reference string, checksum string, err error)
}

// LocalFileStore stores private import files in a local directory for
// development and single-host deployments.
type LocalFileStore struct {
	root string
}

// NewLocalFileStore creates a restricted directory for immutable upload files.
func NewLocalFileStore(root string) (*LocalFileStore, error) {
	if root == "" {
		return nil, fmt.Errorf("import storage directory is required")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve import storage directory: %w", err)
	}
	if err := os.MkdirAll(absolute, 0700); err != nil {
		return nil, fmt.Errorf("create import storage directory: %w", err)
	}
	if err := os.Chmod(absolute, 0700); err != nil {
		return nil, fmt.Errorf("restrict import storage directory: %w", err)
	}
	return &LocalFileStore{root: absolute}, nil
}

// Save writes bytes under a generated name and returns the private reference
// and SHA-256 checksum used by the import audit record.
func (store *LocalFileStore) Save(_ context.Context, data []byte) (string, string, error) {
	fileID, err := uuid.NewRandom()
	if err != nil {
		return "", "", fmt.Errorf("generate import file identifier: %w", err)
	}
	name := fileID.String() + ".csv"
	path := filepath.Join(store.root, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		return "", "", fmt.Errorf("store original import file: %w", err)
	}
	checksum := sha256.Sum256(data)
	return path, hex.EncodeToString(checksum[:]), nil
}

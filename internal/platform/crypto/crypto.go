package crypto

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"gorm.io/gorm"
)

// PrefixV1 is prepended to AES-256-GCM ciphertexts to differentiate encrypted
// credentials from legacy plaintext values.
const PrefixV1 = "enc:v1:"

// Encryptor defines symmetric encryption and decryption operations for credentials at rest.
type Encryptor interface {
	Encrypt(plaintext string) (string, error)
	Decrypt(ciphertext string) (string, error)
}

// AESGCMEncryptor implements authenticated AES-256-GCM encryption.
type AESGCMEncryptor struct {
	gcm cipher.AEAD
}

// ParseKey parses a 256-bit (32-byte) key from raw string, hex (64 chars), or base64.
func ParseKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("encryption key cannot be empty")
	}

	// 1. Try hex decoding if it matches 64 hex characters (32 bytes)
	if len(trimmed) == 64 {
		if b, err := hex.DecodeString(trimmed); err == nil && len(b) == 32 {
			return b, nil
		}
	}

	// 2. Try standard or URL-safe base64 decoding
	if b, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(trimmed); err == nil && len(b) == 32 {
		return b, nil
	}

	// 3. Raw 32-byte string
	if len([]byte(trimmed)) == 32 {
		return []byte(trimmed), nil
	}

	return nil, fmt.Errorf("invalid encryption key: must resolve to exactly 32 bytes (got %d chars)", len(trimmed))
}

// NewAESGCMEncryptor builds an authenticated encryptor using a 32-byte AES key.
func NewAESGCMEncryptor(key []byte) (*AESGCMEncryptor, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("AES-256 requires a 32-byte key, received %d bytes", len(key))
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create AES cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM mode: %w", err)
	}

	return &AESGCMEncryptor{gcm: gcm}, nil
}

// NewFromKeyString parses the raw string key and builds an AESGCMEncryptor.
func NewFromKeyString(rawKey string) (*AESGCMEncryptor, error) {
	key, err := ParseKey(rawKey)
	if err != nil {
		return nil, err
	}
	return NewAESGCMEncryptor(key)
}

// Encrypt encrypts the plaintext using AES-256-GCM with a freshly generated random nonce.
// Returns a prefixed base64 string formatted as "enc:v1:<base64(nonce + ciphertext + tag)>".
func (e *AESGCMEncryptor) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}

	nonce := make([]byte, e.gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate encryption nonce: %w", err)
	}

	// Seal appends ciphertext and authentication tag to nonce
	sealed := e.gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	encoded := base64.StdEncoding.EncodeToString(sealed)
	return PrefixV1 + encoded, nil
}

// Decrypt decrypts an authenticated AES-256-GCM ciphertext.
// If the input does not have the "enc:v1:" prefix, it is treated as a legacy plaintext
// credential during migration and returned as-is.
func (e *AESGCMEncryptor) Decrypt(ciphertext string) (string, error) {
	if ciphertext == "" {
		return "", nil
	}

	if !strings.HasPrefix(ciphertext, PrefixV1) {
		// Legacy unencrypted plaintext credential - returned as-is for backward compatibility.
		return ciphertext, nil
	}

	payload := strings.TrimPrefix(ciphertext, PrefixV1)
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", fmt.Errorf("decode ciphertext base64: %w", err)
	}

	nonceSize := e.gcm.NonceSize()
	if len(raw) < nonceSize {
		return "", errors.New("ciphertext too short: missing nonce")
	}

	nonce := raw[:nonceSize]
	encrypted := raw[nonceSize:]

	plaintext, err := e.gcm.Open(nil, nonce, encrypted, nil)
	if err != nil {
		return "", errors.New("decrypt credential failed: invalid key, tampered data, or corrupted ciphertext")
	}

	return string(plaintext), nil
}

// IsEncrypted returns true if the credential string has the encrypted prefix.
func IsEncrypted(val string) bool {
	return strings.HasPrefix(strings.TrimSpace(val), PrefixV1)
}

// MigratePlaintextCredentials safely migrates unencrypted credentials in the channel_credentials table.
func MigratePlaintextCredentials(ctx context.Context, db *gorm.DB, enc Encryptor) (int, error) {
	if db == nil || enc == nil {
		return 0, errors.New("database and encryptor are required")
	}

	type credentialRow struct {
		ID             string `gorm:"column:id"`
		ValueEncrypted string `gorm:"column:value_encrypted"`
	}

	var rows []credentialRow
	err := db.WithContext(ctx).
		Table("channel_credentials").
		Where("value_encrypted NOT LIKE ? AND value_encrypted != ''", PrefixV1+"%").
		Find(&rows).Error
	if err != nil {
		return 0, fmt.Errorf("query plaintext credentials: %w", err)
	}

	migrated := 0
	for _, row := range rows {
		if IsEncrypted(row.ValueEncrypted) {
			continue
		}

		encrypted, err := enc.Encrypt(row.ValueEncrypted)
		if err != nil {
			return migrated, fmt.Errorf("encrypt credential %s: %w", row.ID, err)
		}

		err = db.WithContext(ctx).
			Table("channel_credentials").
			Where("id = ?", row.ID).
			Update("value_encrypted", encrypted).Error
		if err != nil {
			return migrated, fmt.Errorf("update credential %s: %w", row.ID, err)
		}
		migrated++
	}

	return migrated, nil
}


package crypto

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

func TestParseKey(t *testing.T) {
	// 32-byte raw
	rawKey32 := "12345678901234567890123456789012"
	parsed, err := ParseKey(rawKey32)
	if err != nil || len(parsed) != 32 {
		t.Fatalf("expected 32-byte key from raw, got len=%d err=%v", len(parsed), err)
	}

	// 64-char hex
	hexKey := "a42f8d96a4d69243140b9449ffa3a7e692c3e51daad88ace12a685306fd5bd1c"
	parsedHex, err := ParseKey(hexKey)
	if err != nil || len(parsedHex) != 32 {
		t.Fatalf("expected 32-byte key from hex, got len=%d err=%v", len(parsedHex), err)
	}

	// base64 key
	b64Key := base64.StdEncoding.EncodeToString(parsedHex)
	parsedB64, err := ParseKey(b64Key)
	if err != nil || len(parsedB64) != 32 {
		t.Fatalf("expected 32-byte key from base64, got len=%d err=%v", len(parsedB64), err)
	}

	// Invalid short key
	_, err = ParseKey("too-short")
	if err == nil {
		t.Fatalf("expected error for short key, got nil")
	}

	// Empty key
	_, err = ParseKey("")
	if err == nil {
		t.Fatalf("expected error for empty key, got nil")
	}
}

func TestAESGCMEncryptor_RoundTrip(t *testing.T) {
	hexKey := "a42f8d96a4d69243140b9449ffa3a7e692c3e51daad88ace12a685306fd5bd1c"
	enc, err := NewFromKeyString(hexKey)
	if err != nil {
		t.Fatalf("failed to create encryptor: %v", err)
	}

	token := "EAAG1234567890abcdef_secret_access_token_from_meta"
	encrypted, err := enc.Encrypt(token)
	if err != nil {
		t.Fatalf("failed to encrypt: %v", err)
	}

	if !strings.HasPrefix(encrypted, PrefixV1) {
		t.Fatalf("expected prefix %q, got %q", PrefixV1, encrypted)
	}

	if !IsEncrypted(encrypted) {
		t.Fatalf("IsEncrypted returned false for %s", encrypted)
	}

	decrypted, err := enc.Decrypt(encrypted)
	if err != nil {
		t.Fatalf("failed to decrypt: %v", err)
	}

	if decrypted != token {
		t.Fatalf("decrypted mismatch: expected %q, got %q", token, decrypted)
	}
}

func TestAESGCMEncryptor_NonceRandomness(t *testing.T) {
	hexKey := "a42f8d96a4d69243140b9449ffa3a7e692c3e51daad88ace12a685306fd5bd1c"
	enc, _ := NewFromKeyString(hexKey)

	token := "my-secret-token"
	enc1, _ := enc.Encrypt(token)
	enc2, _ := enc.Encrypt(token)

	if enc1 == enc2 {
		t.Fatalf("encrypting the same plaintext twice must produce different ciphertexts due to random nonces")
	}

	dec1, _ := enc.Decrypt(enc1)
	dec2, _ := enc.Decrypt(enc2)
	if dec1 != token || dec2 != token {
		t.Fatalf("both ciphertexts must decrypt to original token")
	}
}

func TestAESGCMEncryptor_TamperedCiphertext(t *testing.T) {
	hexKey := "a42f8d96a4d69243140b9449ffa3a7e692c3e51daad88ace12a685306fd5bd1c"
	enc, _ := NewFromKeyString(hexKey)

	token := "sensitive_payload"
	encrypted, _ := enc.Encrypt(token)

	// Tamper with the base64 payload
	payload := strings.TrimPrefix(encrypted, PrefixV1)
	raw, _ := base64.StdEncoding.DecodeString(payload)
	// Flip the last byte (auth tag)
	raw[len(raw)-1] ^= 0xFF
	tampered := PrefixV1 + base64.StdEncoding.EncodeToString(raw)

	_, err := enc.Decrypt(tampered)
	if err == nil {
		t.Fatalf("expected decryption error on tampered ciphertext, got nil")
	}
}

func TestAESGCMEncryptor_WrongKeyFails(t *testing.T) {
	key1 := hex.EncodeToString([]byte("12345678901234567890123456789012"))
	key2 := hex.EncodeToString([]byte("99999999999999999999999999999999"))

	enc1, _ := NewFromKeyString(key1)
	enc2, _ := NewFromKeyString(key2)

	encrypted, _ := enc1.Encrypt("secret-value")

	_, err := enc2.Decrypt(encrypted)
	if err == nil {
		t.Fatalf("expected error when decrypting with wrong key, got nil")
	}
}

func TestAESGCMEncryptor_LegacyPlaintextFallback(t *testing.T) {
	hexKey := "a42f8d96a4d69243140b9449ffa3a7e692c3e51daad88ace12a685306fd5bd1c"
	enc, _ := NewFromKeyString(hexKey)

	legacyPlaintext := "EAAG_plain_unencrypted_legacy_token"
	if IsEncrypted(legacyPlaintext) {
		t.Fatalf("legacyPlaintext should not be reported as encrypted")
	}

	decrypted, err := enc.Decrypt(legacyPlaintext)
	if err != nil {
		t.Fatalf("legacy plaintext should not error: %v", err)
	}

	if decrypted != legacyPlaintext {
		t.Fatalf("expected legacy plaintext to be returned as-is: expected %q, got %q", legacyPlaintext, decrypted)
	}
}

func TestAESGCMEncryptor_EmptyAndInvalidLengths(t *testing.T) {
	hexKey := "a42f8d96a4d69243140b9449ffa3a7e692c3e51daad88ace12a685306fd5bd1c"
	enc, _ := NewFromKeyString(hexKey)

	// Empty string
	dec, err := enc.Decrypt("")
	if err != nil || dec != "" {
		t.Fatalf("expected empty string from empty decrypt")
	}

	encEmpty, err := enc.Encrypt("")
	if err != nil || encEmpty != "" {
		t.Fatalf("expected empty string from empty encrypt")
	}

	// Corrupted base64
	_, err = enc.Decrypt(PrefixV1 + "invalid-base64-!@#$%^")
	if err == nil {
		t.Fatalf("expected error for corrupted base64")
	}

	// Short ciphertext (less than nonce size)
	shortB64 := base64.StdEncoding.EncodeToString([]byte("short"))
	_, err = enc.Decrypt(PrefixV1 + shortB64)
	if err == nil {
		t.Fatalf("expected error for too-short ciphertext")
	}
}


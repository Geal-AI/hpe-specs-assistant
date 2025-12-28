// Package license provides license generation, validation, and key derivation for Geal.AI products.
package license

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/hkdf"
)

// License represents a Geal.AI product license
type License struct {
	// Header (visible in license key)
	Version int    `json:"v"`
	ID      string `json:"id"` // Unique license ID (stored in 1Password)

	// Encrypted payload
	Customer   string    `json:"customer"`
	Email      string    `json:"email,omitempty"`
	Products   []string  `json:"products"` // e.g., ["hpe-proliant-gen12", "hpe-proliant-gen11"]
	IssuedAt   time.Time `json:"issued_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	MaxKBFiles int       `json:"max_kb_files"`          // Max .gealkb files
	MaxEntries int       `json:"max_entries"`           // Max total Q&A entries
	Features   []string  `json:"features,omitempty"`    // Feature flags
	HardwareID string    `json:"hardware_id,omitempty"` // Optional hardware lock

	// Internal (not serialized)
	masterKey []byte `json:"-"`
}

// LicenseKey is the string format of a license
// Format: GEAL-{VERSION}-{ID}-{ENCRYPTED_PAYLOAD}-{CHECKSUM}
type LicenseKey string

// GenerateOptions configures license generation
type GenerateOptions struct {
	Customer   string
	Email      string
	Products   []string
	Duration   time.Duration
	MaxKBFiles int
	MaxEntries int
	Features   []string
	HardwareID string
}

// MasterKey is used to encrypt/decrypt licenses
// This should be stored securely (1Password)
type MasterKey struct {
	ID      string    `json:"id"`
	Key     []byte    `json:"key"`
	Created time.Time `json:"created"`
}

// GenerateMasterKey creates a new master key for license encryption
func GenerateMasterKey() (*MasterKey, error) {
	key := make([]byte, 32) // AES-256
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generating random key: %w", err)
	}

	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return nil, fmt.Errorf("generating key ID: %w", err)
	}

	return &MasterKey{
		ID:      fmt.Sprintf("MK-%s", base64.RawURLEncoding.EncodeToString(id)),
		Key:     key,
		Created: time.Now().UTC(),
	}, nil
}

// Generate creates a new license with the given options
func Generate(masterKey *MasterKey, opts GenerateOptions) (*License, LicenseKey, error) {
	if opts.Customer == "" {
		return nil, "", errors.New("customer name required")
	}
	if len(opts.Products) == 0 {
		return nil, "", errors.New("at least one product required")
	}
	if opts.Duration <= 0 {
		opts.Duration = 365 * 24 * time.Hour // Default 1 year
	}
	if opts.MaxKBFiles <= 0 {
		opts.MaxKBFiles = 10
	}
	if opts.MaxEntries <= 0 {
		opts.MaxEntries = 50000
	}

	// Generate unique license ID
	idBytes := make([]byte, 6)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, "", fmt.Errorf("generating license ID: %w", err)
	}

	now := time.Now().UTC()
	license := &License{
		Version:    1,
		ID:         base64.RawURLEncoding.EncodeToString(idBytes),
		Customer:   opts.Customer,
		Email:      opts.Email,
		Products:   opts.Products,
		IssuedAt:   now,
		ExpiresAt:  now.Add(opts.Duration),
		MaxKBFiles: opts.MaxKBFiles,
		MaxEntries: opts.MaxEntries,
		Features:   opts.Features,
		HardwareID: opts.HardwareID,
		masterKey:  masterKey.Key,
	}

	// Encode to license key
	key, err := license.Encode(masterKey)
	if err != nil {
		return nil, "", fmt.Errorf("encoding license: %w", err)
	}

	return license, key, nil
}

// Encode converts a license to an encrypted license key string
func (l *License) Encode(masterKey *MasterKey) (LicenseKey, error) {
	// Serialize payload
	payload, err := json.Marshal(l)
	if err != nil {
		return "", fmt.Errorf("marshaling license: %w", err)
	}

	// Derive encryption key from master key + license ID
	encKey := deriveKey(masterKey.Key, []byte("license-encryption-"+l.ID), 32)

	// Encrypt payload with AES-GCM
	block, err := aes.NewCipher(encKey)
	if err != nil {
		return "", fmt.Errorf("creating cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("creating GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generating nonce: %w", err)
	}

	encrypted := gcm.Seal(nonce, nonce, payload, nil)
	encryptedB64 := base64.RawURLEncoding.EncodeToString(encrypted)

	// Create checksum
	checksum := computeChecksum(masterKey.Key, l.ID, encryptedB64)

	// Format: GEAL-V{VERSION}-{ID}-{ENCRYPTED}-{CHECKSUM}
	key := fmt.Sprintf("GEAL-V%d-%s-%s-%s", l.Version, l.ID, encryptedB64, checksum)

	return LicenseKey(key), nil
}

// Parse validates and decodes a license key
func Parse(key LicenseKey, masterKey *MasterKey) (*License, error) {
	parts := strings.Split(string(key), "-")
	if len(parts) < 5 || parts[0] != "GEAL" {
		return nil, errors.New("invalid license key format")
	}

	// Parse version
	var version int
	if _, err := fmt.Sscanf(parts[1], "V%d", &version); err != nil {
		return nil, fmt.Errorf("invalid version: %w", err)
	}
	if version != 1 {
		return nil, fmt.Errorf("unsupported license version: %d", version)
	}

	licenseID := parts[2]

	// Reconstruct encrypted payload (may contain dashes in base64)
	checksum := parts[len(parts)-1]
	encryptedB64 := strings.Join(parts[3:len(parts)-1], "-")

	// Verify checksum
	expectedChecksum := computeChecksum(masterKey.Key, licenseID, encryptedB64)
	if checksum != expectedChecksum {
		return nil, errors.New("invalid license checksum")
	}

	// Decode and decrypt
	encrypted, err := base64.RawURLEncoding.DecodeString(encryptedB64)
	if err != nil {
		return nil, fmt.Errorf("decoding payload: %w", err)
	}

	// Derive decryption key
	encKey := deriveKey(masterKey.Key, []byte("license-encryption-"+licenseID), 32)

	block, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, fmt.Errorf("creating cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("creating GCM: %w", err)
	}

	if len(encrypted) < gcm.NonceSize() {
		return nil, errors.New("encrypted data too short")
	}

	nonce := encrypted[:gcm.NonceSize()]
	ciphertext := encrypted[gcm.NonceSize():]

	payload, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("decrypting license: %w", err)
	}

	// Deserialize
	var license License
	if err := json.Unmarshal(payload, &license); err != nil {
		return nil, fmt.Errorf("unmarshaling license: %w", err)
	}

	license.masterKey = masterKey.Key

	return &license, nil
}

// Validate checks if the license is currently valid
func (l *License) Validate() error {
	now := time.Now().UTC()

	if now.Before(l.IssuedAt) {
		return errors.New("license not yet valid")
	}

	if now.After(l.ExpiresAt) {
		return fmt.Errorf("license expired on %s", l.ExpiresAt.Format("2006-01-02"))
	}

	return nil
}

// IsProductAllowed checks if a product is covered by this license
func (l *License) IsProductAllowed(product string) bool {
	for _, p := range l.Products {
		if p == product || p == "*" {
			return true
		}
	}
	return false
}

// HasFeature checks if a feature flag is enabled
func (l *License) HasFeature(feature string) bool {
	for _, f := range l.Features {
		if f == feature {
			return true
		}
	}
	return false
}

// DeriveDataKey derives an encryption key for .gealkb/.gealai files
func (l *License) DeriveDataKey(purpose string) []byte {
	return deriveKey(l.masterKey, []byte("data-encryption-"+l.ID+"-"+purpose), 32)
}

// DeriveDataKeyWithMaster derives data key using provided master key
// Used when license is parsed without 1Password access
func (l *License) DeriveDataKeyWithMaster(masterKey []byte, purpose string) []byte {
	return deriveKey(masterKey, []byte("data-encryption-"+l.ID+"-"+purpose), 32)
}

// ParseWithMasterKey parses a license key using an explicit master key
// Used in server deployments without 1Password access
func ParseWithMasterKey(key LicenseKey, masterKeyBytes []byte) (*License, error) {
	mk := &MasterKey{Key: masterKeyBytes}
	return Parse(key, mk)
}

// DaysRemaining returns the number of days until expiration
func (l *License) DaysRemaining() int {
	remaining := time.Until(l.ExpiresAt)
	if remaining < 0 {
		return 0
	}
	return int(remaining.Hours() / 24)
}

// String returns a human-readable summary of the license
func (l *License) String() string {
	status := "Valid"
	if err := l.Validate(); err != nil {
		status = fmt.Sprintf("Invalid: %v", err)
	}

	return fmt.Sprintf(`Geal.AI License
  ID:         %s
  Customer:   %s
  Products:   %s
  Issued:     %s
  Expires:    %s (%d days remaining)
  Max Files:  %d
  Max Entries:%d
  Status:     %s`,
		l.ID,
		l.Customer,
		strings.Join(l.Products, ", "),
		l.IssuedAt.Format("2006-01-02"),
		l.ExpiresAt.Format("2006-01-02"),
		l.DaysRemaining(),
		l.MaxKBFiles,
		l.MaxEntries,
		status,
	)
}

// Helper functions

func deriveKey(masterKey, info []byte, length int) []byte {
	reader := hkdf.New(sha256.New, masterKey, nil, info)
	key := make([]byte, length)
	reader.Read(key)
	return key
}

func computeChecksum(masterKey []byte, licenseID, payload string) string {
	h := hmac.New(sha256.New, masterKey)
	h.Write([]byte(licenseID))
	h.Write([]byte(payload))
	sum := h.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(sum[:8]) // First 8 bytes
}

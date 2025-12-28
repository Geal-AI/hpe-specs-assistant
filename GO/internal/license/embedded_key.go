package license

import (
	"encoding/base64"
)

// EmbeddedMasterKey is set at build time using ldflags
// Build with: go build -ldflags "-X hpe-specs/internal/license.EmbeddedMasterKey=BASE64_KEY_HERE"
var EmbeddedMasterKey string

// GetEmbeddedMasterKey returns the embedded master key if available
func GetEmbeddedMasterKey() []byte {
	if EmbeddedMasterKey == "" {
		return nil
	}

	// Decode base64
	key, err := decodeBase64(EmbeddedMasterKey)
	if err != nil {
		return nil
	}

	return key
}

// decodeBase64 decodes a base64 string (supports multiple formats)
func decodeBase64(s string) ([]byte, error) {
	// Try standard base64 first
	if data, err := base64.StdEncoding.DecodeString(s); err == nil {
		return data, nil
	}
	// Try URL-safe base64
	if data, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return data, nil
	}
	// Try with padding
	if data, err := base64.URLEncoding.DecodeString(s); err == nil {
		return data, nil
	}
	return nil, base64.CorruptInputError(0)
}

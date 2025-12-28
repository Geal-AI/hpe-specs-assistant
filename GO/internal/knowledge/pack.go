// Package knowledge provides encrypted knowledge pack storage for Geal.AI products.
// .gealkb files contain ingested specification data (read-only after creation)
// .gealai files contain learned data (Q&A pairs discovered during operation)
package knowledge

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

const (
	// File signatures
	MagicKB = "GEALKB01" // Knowledge base (specs)
	MagicAI = "GEALAI01" // Learning data

	// Current format version
	FormatVersion = 1

	// Flags
	FlagCompressed = 1 << 0
	FlagEncrypted  = 1 << 1
)

// PackHeader is the unencrypted header of a .gealkb or .gealai file
type PackHeader struct {
	Magic      [8]byte  // "GEALKB01" or "GEALAI01"
	Version    uint16   // Format version
	Flags      uint16   // Compression, encryption flags
	Created    int64    // Unix timestamp
	Salt       [16]byte // For key derivation
	HMAC       [32]byte // HMAC of encrypted content
	ContentLen uint64   // Length of encrypted content
}

// KnowledgePack represents a .gealkb file (specification data)
type KnowledgePack struct {
	// Metadata
	ID          string    `json:"id"`
	Name        string    `json:"name"` // e.g., "HPE ProLiant Gen12"
	Description string    `json:"description"`
	Version     string    `json:"version"` // Content version
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`

	// Source files that were ingested
	Sources []SourceFile `json:"sources"`

	// Specification data
	ModelFacts    map[string]*ModelFacts      `json:"model_facts"`
	MismatchRules []*MismatchRule             `json:"mismatch_rules"`
	CanonicalQA   map[string]*CanonicalAnswer `json:"canonical_qa"` // normalized question -> answer
	Components    map[string]*Component       `json:"components"`   // SKU -> component info

	// Index for fast lookups
	Keywords map[string][]string `json:"keywords"` // keyword -> list of Q&A keys
}

// SourceFile tracks ingested source documents
type SourceFile struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Checksum string    `json:"checksum"` // SHA256
	Ingested time.Time `json:"ingested"`
}

// ModelFacts contains static knowledge about a server model
type ModelFacts struct {
	ModelName            string   `json:"model_name"`
	ProcessorBrand       string   `json:"processor_brand"`
	ProcessorFamily      string   `json:"processor_family"`
	ProcessorGeneration  string   `json:"processor_generation,omitempty"`
	MaxProcessors        int      `json:"max_processors"`
	MemoryType           string   `json:"memory_type"`
	MaxMemoryTB          float64  `json:"max_memory_tb,omitempty"`
	ManagementController string   `json:"management_controller"`
	FormFactor           string   `json:"form_factor,omitempty"`
	PCIeGeneration       int      `json:"pcie_generation,omitempty"`
	SupportedFeatures    []string `json:"supported_features,omitempty"`
}

// MismatchRule detects incorrect assumptions in queries
type MismatchRule struct {
	ID                int    `json:"id"`
	RuleName          string `json:"rule_name"`
	Description       string `json:"description,omitempty"`
	TriggerPattern    string `json:"trigger_pattern"` // Regex pattern
	AppliesToModel    string `json:"applies_to_model,omitempty"`
	CorrectionType    string `json:"correction_type"`
	CorrectionMessage string `json:"correction_message"`
	Priority          int    `json:"priority"`
}

// CanonicalAnswer represents a verified Q&A pair
type CanonicalAnswer struct {
	ID           int      `json:"id"`
	Question     string   `json:"question"`      // Original question text
	QuestionNorm string   `json:"question_norm"` // Normalized for matching
	Category     string   `json:"category"`
	ModelScope   string   `json:"model_scope,omitempty"`
	Answer       string   `json:"answer"`
	Source       string   `json:"source"` // Where this answer came from
	Confidence   float64  `json:"confidence"`
	Keywords     []string `json:"keywords,omitempty"`
}

// Component represents a product component (processor, memory, GPU, etc.)
type Component struct {
	SKU         string            `json:"sku"`
	Type        string            `json:"type"` // processor, memory, gpu, storage, etc.
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Specs       map[string]string `json:"specs,omitempty"`  // Flexible key-value specs
	Models      []string          `json:"models,omitempty"` // Compatible server models
}

// LearningPack represents a .gealai file (learned data)
type LearningPack struct {
	// Metadata
	ID      string    `json:"id"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`

	// Learned Q&A pairs (promoted from interactions)
	LearnedQA map[string]*LearnedAnswer `json:"learned_qa"`

	// Interaction history (for analysis)
	Interactions []*Interaction `json:"interactions,omitempty"`

	// Statistics
	Statistics LearningStatistics `json:"stats"`
}

// LearnedAnswer is a Q&A pair discovered through usage
type LearnedAnswer struct {
	Question     string    `json:"question"`
	QuestionNorm string    `json:"question_norm"`
	Answer       string    `json:"answer"`
	HitCount     int       `json:"hit_count"`
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `json:"last_seen"`
	Confidence   float64   `json:"confidence"`
	Verified     bool      `json:"verified"` // Manually verified
}

// Interaction records a single Q&A interaction
type Interaction struct {
	Timestamp  time.Time `json:"timestamp"`
	Question   string    `json:"question"`
	Answer     string    `json:"answer"`
	Source     string    `json:"source"` // canonical, learned, llm
	ResponseMS int       `json:"response_ms"`
	ModelUsed  string    `json:"model_used,omitempty"`
}

// LearningStatistics tracks usage statistics
type LearningStatistics struct {
	TotalQueries  int       `json:"total_queries"`
	CanonicalHits int       `json:"canonical_hits"`
	LearnedHits   int       `json:"learned_hits"`
	LLMQueries    int       `json:"llm_queries"`
	AvgResponseMS int       `json:"avg_response_ms"`
	LastQuery     time.Time `json:"last_query"`
}

// NewKnowledgePack creates a new empty knowledge pack
func NewKnowledgePack(name, description string) *KnowledgePack {
	now := time.Now().UTC()
	id := generateID()

	return &KnowledgePack{
		ID:            id,
		Name:          name,
		Description:   description,
		Version:       "1.0.0",
		Created:       now,
		Updated:       now,
		Sources:       []SourceFile{},
		ModelFacts:    make(map[string]*ModelFacts),
		MismatchRules: []*MismatchRule{},
		CanonicalQA:   make(map[string]*CanonicalAnswer),
		Components:    make(map[string]*Component),
		Keywords:      make(map[string][]string),
	}
}

// NewLearningPack creates a new empty learning pack
func NewLearningPack() *LearningPack {
	now := time.Now().UTC()

	return &LearningPack{
		ID:           generateID(),
		Created:      now,
		Updated:      now,
		LearnedQA:    make(map[string]*LearnedAnswer),
		Interactions: []*Interaction{},
		Statistics:   LearningStatistics{},
	}
}

// Save writes a knowledge pack to an encrypted .gealkb file
func (kp *KnowledgePack) Save(path string, key []byte) error {
	return savePack(path, MagicKB, kp, key)
}

// Save writes a learning pack to an encrypted .gealai file
func (lp *LearningPack) Save(path string, key []byte) error {
	lp.Updated = time.Now().UTC()
	return savePack(path, MagicAI, lp, key)
}

// LoadKnowledgePack reads and decrypts a .gealkb file
func LoadKnowledgePack(path string, key []byte) (*KnowledgePack, error) {
	var kp KnowledgePack
	if err := loadPack(path, MagicKB, &kp, key); err != nil {
		return nil, err
	}
	return &kp, nil
}

// LoadLearningPack reads and decrypts a .gealai file
func LoadLearningPack(path string, key []byte) (*LearningPack, error) {
	var lp LearningPack
	if err := loadPack(path, MagicAI, &lp, key); err != nil {
		return nil, err
	}
	return &lp, nil
}

// Internal save function
func savePack(path, magic string, data interface{}, key []byte) error {
	// Serialize to JSON
	jsonData, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("marshaling data: %w", err)
	}

	// Compress
	var compressed bytes.Buffer
	gzw := gzip.NewWriter(&compressed)
	if _, err := gzw.Write(jsonData); err != nil {
		return fmt.Errorf("compressing: %w", err)
	}
	if err := gzw.Close(); err != nil {
		return fmt.Errorf("closing compressor: %w", err)
	}

	// Generate salt for this file
	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return fmt.Errorf("generating salt: %w", err)
	}

	// Derive file-specific key
	fileKey := deriveFileKey(key, salt[:])

	// Encrypt with AES-GCM
	block, err := aes.NewCipher(fileKey)
	if err != nil {
		return fmt.Errorf("creating cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("creating GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("generating nonce: %w", err)
	}

	encrypted := gcm.Seal(nonce, nonce, compressed.Bytes(), nil)

	// Compute HMAC
	h := hmac.New(sha256.New, key)
	h.Write(encrypted)
	var hmacSum [32]byte
	copy(hmacSum[:], h.Sum(nil))

	// Build header
	header := PackHeader{
		Version:    FormatVersion,
		Flags:      FlagCompressed | FlagEncrypted,
		Created:    time.Now().UTC().Unix(),
		Salt:       salt,
		HMAC:       hmacSum,
		ContentLen: uint64(len(encrypted)),
	}
	copy(header.Magic[:], magic)

	// Write file
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("creating file: %w", err)
	}
	defer f.Close()

	// Write header
	if err := binary.Write(f, binary.LittleEndian, &header); err != nil {
		return fmt.Errorf("writing header: %w", err)
	}

	// Write encrypted content
	if _, err := f.Write(encrypted); err != nil {
		return fmt.Errorf("writing content: %w", err)
	}

	return nil
}

// Internal load function
func loadPack(path, expectedMagic string, data interface{}, key []byte) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening file: %w", err)
	}
	defer f.Close()

	// Read header
	var header PackHeader
	if err := binary.Read(f, binary.LittleEndian, &header); err != nil {
		return fmt.Errorf("reading header: %w", err)
	}

	// Verify magic
	if string(header.Magic[:]) != expectedMagic {
		return fmt.Errorf("invalid file format (expected %s, got %s)", expectedMagic, string(header.Magic[:]))
	}

	// Check version
	if header.Version != FormatVersion {
		return fmt.Errorf("unsupported format version: %d", header.Version)
	}

	// Read encrypted content
	encrypted := make([]byte, header.ContentLen)
	if _, err := io.ReadFull(f, encrypted); err != nil {
		return fmt.Errorf("reading content: %w", err)
	}

	// Verify HMAC
	h := hmac.New(sha256.New, key)
	h.Write(encrypted)
	if !hmac.Equal(h.Sum(nil), header.HMAC[:]) {
		return errors.New("invalid key or corrupted file (HMAC mismatch)")
	}

	// Derive file-specific key
	fileKey := deriveFileKey(key, header.Salt[:])

	// Decrypt
	block, err := aes.NewCipher(fileKey)
	if err != nil {
		return fmt.Errorf("creating cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("creating GCM: %w", err)
	}

	if len(encrypted) < gcm.NonceSize() {
		return errors.New("encrypted data too short")
	}

	nonce := encrypted[:gcm.NonceSize()]
	ciphertext := encrypted[gcm.NonceSize():]

	compressed, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return fmt.Errorf("decrypting: %w", err)
	}

	// Decompress
	gzr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return fmt.Errorf("creating decompressor: %w", err)
	}
	defer gzr.Close()

	jsonData, err := io.ReadAll(gzr)
	if err != nil {
		return fmt.Errorf("decompressing: %w", err)
	}

	// Deserialize
	if err := json.Unmarshal(jsonData, data); err != nil {
		return fmt.Errorf("unmarshaling: %w", err)
	}

	return nil
}

// deriveFileKey derives a file-specific key from the license key and salt
func deriveFileKey(licenseKey, salt []byte) []byte {
	h := sha256.New()
	h.Write(licenseKey)
	h.Write(salt)
	h.Write([]byte("geal-file-encryption-v1"))
	return h.Sum(nil)
}

// generateID creates a unique ID
func generateID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return fmt.Sprintf("%x", b)
}

// Stats returns statistics about the knowledge pack
func (kp *KnowledgePack) Stats() map[string]int {
	return map[string]int{
		"sources":        len(kp.Sources),
		"model_facts":    len(kp.ModelFacts),
		"mismatch_rules": len(kp.MismatchRules),
		"canonical_qa":   len(kp.CanonicalQA),
		"components":     len(kp.Components),
	}
}

// Stats returns statistics about the learning pack
func (lp *LearningPack) Stats() map[string]int {
	return map[string]int{
		"learned_qa":    len(lp.LearnedQA),
		"interactions":  len(lp.Interactions),
		"total_queries": lp.Statistics.TotalQueries,
	}
}

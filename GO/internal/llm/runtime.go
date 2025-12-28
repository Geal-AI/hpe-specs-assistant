package llm

import (
	"context"
	"fmt"
	"io"
)

// CompletionRequest represents a request for text completion
type CompletionRequest struct {
	Prompt      string
	MaxTokens   int
	Temperature float32
	TopP        float32
	TopK        int
	Stop        []string
}

// CompletionResponse represents a completion response
type CompletionResponse struct {
	Text         string
	TokensUsed   int
	FinishReason string
}

// Runtime is the interface for LLM runtimes
type Runtime interface {
	// Load loads the model into memory
	Load(ctx context.Context) error

	// Unload unloads the model from memory
	Unload() error

	// Complete generates a completion for the given prompt
	Complete(ctx context.Context, req *CompletionRequest) (*CompletionResponse, error)

	// CompleteStream generates a streaming completion
	CompleteStream(ctx context.Context, req *CompletionRequest, writer io.Writer) error

	// IsLoaded returns true if the model is loaded
	IsLoaded() bool

	// TokenCount estimates the token count for a string
	TokenCount(text string) int
}

// Manager manages LLM runtime instances
type Manager struct {
	config  *Config
	runtime Runtime
}

// NewManager creates a new LLM manager
func NewManager(config *Config) *Manager {
	return &Manager{
		config: config,
	}
}

// Initialize initializes the LLM runtime
func (m *Manager) Initialize(ctx context.Context) error {
	if m.config.ModelPath == "" {
		return fmt.Errorf("model path not configured")
	}

	// Create the appropriate runtime based on available backends
	runtime, err := NewLlamaRuntime(m.config)
	if err != nil {
		return fmt.Errorf("creating runtime: %w", err)
	}

	m.runtime = runtime

	// Load the model
	if err := runtime.Load(ctx); err != nil {
		return fmt.Errorf("loading model: %w", err)
	}

	return nil
}

// Complete generates a completion
func (m *Manager) Complete(ctx context.Context, prompt string) (string, error) {
	if m.runtime == nil || !m.runtime.IsLoaded() {
		return "", fmt.Errorf("LLM not initialized")
	}

	req := &CompletionRequest{
		Prompt:      prompt,
		MaxTokens:   m.config.MaxTokens,
		Temperature: m.config.Temperature,
		TopP:        m.config.TopP,
		TopK:        m.config.TopK,
	}

	resp, err := m.runtime.Complete(ctx, req)
	if err != nil {
		return "", err
	}

	return resp.Text, nil
}

// CompleteWithOptions generates a completion with custom options
func (m *Manager) CompleteWithOptions(ctx context.Context, req *CompletionRequest) (*CompletionResponse, error) {
	if m.runtime == nil || !m.runtime.IsLoaded() {
		return nil, fmt.Errorf("LLM not initialized")
	}

	return m.runtime.Complete(ctx, req)
}

// Shutdown shuts down the LLM runtime
func (m *Manager) Shutdown() error {
	if m.runtime != nil {
		return m.runtime.Unload()
	}
	return nil
}

// IsAvailable returns true if the LLM is available
func (m *Manager) IsAvailable() bool {
	return m.runtime != nil && m.runtime.IsLoaded()
}

// TokenCount estimates token count
func (m *Manager) TokenCount(text string) int {
	if m.runtime != nil {
		return m.runtime.TokenCount(text)
	}
	// Rough estimate: ~4 chars per token
	return len(text) / 4
}

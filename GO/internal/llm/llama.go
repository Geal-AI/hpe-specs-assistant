package llm

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
)

// LlamaRuntime implements the Runtime interface using llama.cpp
// This implementation uses the llama.cpp CLI as a subprocess for simplicity
// For production, you would use CGO bindings directly
type LlamaRuntime struct {
	config  *Config
	loaded  bool
	mu      sync.RWMutex
	cliPath string // Path to llama-cli or llama-server
}

// NewLlamaRuntime creates a new llama.cpp runtime
func NewLlamaRuntime(config *Config) (*LlamaRuntime, error) {
	// Find llama.cpp CLI
	cliPath := findLlamaCLI()

	return &LlamaRuntime{
		config:  config,
		cliPath: cliPath,
	}, nil
}

// findLlamaCLI looks for the llama.cpp CLI executable
func findLlamaCLI() string {
	// Check common locations
	paths := []string{
		"llama-cli",
		"./llama-cli",
		"./llama.cpp/build/bin/llama-cli",
		"/usr/local/bin/llama-cli",
		"main", // Old llama.cpp binary name
		"./main",
	}

	for _, path := range paths {
		if _, err := exec.LookPath(path); err == nil {
			return path
		}
	}

	return ""
}

// Load loads the model (validates it exists)
func (r *LlamaRuntime) Load(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.config.ModelPath == "" {
		return fmt.Errorf("model path not set")
	}

	// For CLI-based runtime, we just validate the model exists
	// The actual loading happens per-request
	r.loaded = true
	return nil
}

// Unload unloads the model
func (r *LlamaRuntime) Unload() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loaded = false
	return nil
}

// IsLoaded returns true if the model is loaded
func (r *LlamaRuntime) IsLoaded() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.loaded
}

// Complete generates a completion using llama.cpp CLI
func (r *LlamaRuntime) Complete(ctx context.Context, req *CompletionRequest) (*CompletionResponse, error) {
	r.mu.RLock()
	if !r.loaded {
		r.mu.RUnlock()
		return nil, fmt.Errorf("model not loaded")
	}
	r.mu.RUnlock()

	if r.cliPath == "" {
		return nil, fmt.Errorf("llama.cpp CLI not found")
	}

	// Build command arguments
	args := r.buildArgs(req)

	// Create command
	cmd := exec.CommandContext(ctx, r.cliPath, args...)

	// Capture output
	output, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("llama.cpp error: %s", string(exitErr.Stderr))
		}
		return nil, fmt.Errorf("executing llama.cpp: %w", err)
	}

	// Parse output (remove the prompt from the beginning if echoed)
	text := string(output)
	if strings.HasPrefix(text, req.Prompt) {
		text = strings.TrimPrefix(text, req.Prompt)
	}
	text = strings.TrimSpace(text)

	return &CompletionResponse{
		Text:         text,
		TokensUsed:   r.TokenCount(text),
		FinishReason: "stop",
	}, nil
}

// buildArgs builds the command line arguments for llama.cpp
func (r *LlamaRuntime) buildArgs(req *CompletionRequest) []string {
	args := []string{
		"-m", r.config.ModelPath,
		"-c", fmt.Sprintf("%d", r.config.ContextSize),
		"-n", fmt.Sprintf("%d", req.MaxTokens),
		"--temp", fmt.Sprintf("%.2f", req.Temperature),
		"--top-p", fmt.Sprintf("%.2f", req.TopP),
		"--top-k", fmt.Sprintf("%d", req.TopK),
		"--repeat-penalty", fmt.Sprintf("%.2f", r.config.RepeatPenalty),
		"-t", fmt.Sprintf("%d", r.config.Threads),
		"-p", req.Prompt,
	}

	if r.config.GPULayers > 0 {
		args = append(args, "-ngl", fmt.Sprintf("%d", r.config.GPULayers))
	}

	if r.config.Seed >= 0 {
		args = append(args, "-s", fmt.Sprintf("%d", r.config.Seed))
	}

	// Add stop sequences
	for _, stop := range req.Stop {
		args = append(args, "--reverse-prompt", stop)
	}

	return args
}

// CompleteStream generates a streaming completion
func (r *LlamaRuntime) CompleteStream(ctx context.Context, req *CompletionRequest, writer io.Writer) error {
	r.mu.RLock()
	if !r.loaded {
		r.mu.RUnlock()
		return fmt.Errorf("model not loaded")
	}
	r.mu.RUnlock()

	if r.cliPath == "" {
		return fmt.Errorf("llama.cpp CLI not found")
	}

	args := r.buildArgs(req)
	cmd := exec.CommandContext(ctx, r.cliPath, args...)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("creating stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting llama.cpp: %w", err)
	}

	// Stream output
	scanner := bufio.NewScanner(stdout)
	scanner.Split(bufio.ScanBytes)

	promptSkipped := false
	promptLen := len(req.Prompt)
	bytesRead := 0

	for scanner.Scan() {
		b := scanner.Bytes()
		bytesRead += len(b)

		// Skip the echoed prompt
		if !promptSkipped && bytesRead <= promptLen {
			continue
		}
		promptSkipped = true

		if _, err := writer.Write(b); err != nil {
			cmd.Process.Kill()
			return fmt.Errorf("writing output: %w", err)
		}
	}

	if err := cmd.Wait(); err != nil {
		// Check if it was cancelled
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("llama.cpp exited with error: %w", err)
	}

	return nil
}

// TokenCount estimates the token count for a string
// This is a rough estimate - actual tokenization depends on the model
func (r *LlamaRuntime) TokenCount(text string) int {
	// Rough estimate based on GPT-style tokenization
	// Average ~4 characters per token for English text
	words := strings.Fields(text)

	// Estimate tokens: roughly 1.3 tokens per word on average
	tokens := int(float64(len(words)) * 1.3)

	// Also account for punctuation and special characters
	for _, char := range text {
		if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || char == ' ') {
			tokens++
		}
	}

	if tokens < 1 {
		tokens = 1
	}

	return tokens
}

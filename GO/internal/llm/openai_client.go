package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAIClient is a client for OpenAI-compatible APIs (Ollama, llama.cpp server, vLLM, etc.)
type OpenAIClient struct {
	baseURL    string
	apiKey     string
	model      string
	httpClient *http.Client
}

// OpenAIConfig holds configuration for the OpenAI client
type OpenAIConfig struct {
	// BaseURL is the base URL for the API (e.g., "http://localhost:11434/v1")
	BaseURL string

	// APIKey is the API key (optional for local servers)
	APIKey string

	// Model is the model name to use (e.g., "llama3.1", "mistral", "qwen2.5")
	Model string

	// Timeout for HTTP requests
	Timeout time.Duration
}

// DefaultOpenAIConfig returns default configuration for Ollama
func DefaultOpenAIConfig() *OpenAIConfig {
	return &OpenAIConfig{
		BaseURL: "http://localhost:11434/v1",
		APIKey:  "",
		Model:   "llama3.1",
		Timeout: 120 * time.Second,
	}
}

// NewOpenAIClient creates a new OpenAI-compatible client
func NewOpenAIClient(config *OpenAIConfig) *OpenAIClient {
	return &OpenAIClient{
		baseURL: config.BaseURL,
		apiKey:  config.APIKey,
		model:   config.Model,
		httpClient: &http.Client{
			Timeout: config.Timeout,
		},
	}
}

// ChatMessage represents a message in the chat
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatCompletionRequest is the request body for chat completions
type ChatCompletionRequest struct {
	Model       string        `json:"model"`
	Messages    []ChatMessage `json:"messages"`
	Temperature float32       `json:"temperature,omitempty"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
	TopP        float32       `json:"top_p,omitempty"`
	Stream      bool          `json:"stream,omitempty"`
}

// ChatCompletionResponse is the response from chat completions
type ChatCompletionResponse struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	Model   string `json:"model"`
	Choices []struct {
		Index   int `json:"index"`
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

// Complete sends a chat completion request and returns the response
func (c *OpenAIClient) Complete(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	messages := []ChatMessage{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: userPrompt},
	}

	return c.CompleteMessages(ctx, messages)
}

// CompleteMessages sends a chat completion request with custom messages
func (c *OpenAIClient) CompleteMessages(ctx context.Context, messages []ChatMessage) (string, error) {
	req := ChatCompletionRequest{
		Model:       c.model,
		Messages:    messages,
		Temperature: 0.3, // Lower temperature for factual responses
		MaxTokens:   2048,
		Stream:      false,
	}

	reqBody, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("marshaling request: %w", err)
	}

	url := fmt.Sprintf("%s/chat/completions", c.baseURL)
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(reqBody))
	if err != nil {
		return "", fmt.Errorf("creating request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("sending request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("API error (status %d): %s", resp.StatusCode, string(body))
	}

	var chatResp ChatCompletionResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", fmt.Errorf("decoding response: %w", err)
	}

	if len(chatResp.Choices) == 0 {
		return "", fmt.Errorf("no choices in response")
	}

	return chatResp.Choices[0].Message.Content, nil
}

// StreamChunk represents a chunk from a streaming response
type StreamChunk struct {
	Content      string
	FinishReason string
	Error        error
}

// ChatCompletionChunk is a streaming response chunk
type ChatCompletionChunk struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	Model   string `json:"model"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Role    string `json:"role,omitempty"`
			Content string `json:"content,omitempty"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
}

// CompleteStream sends a streaming chat completion request
// The callback is called for each chunk of content received
func (c *OpenAIClient) CompleteStream(ctx context.Context, systemPrompt, userPrompt string, callback func(chunk string) error) error {
	messages := []ChatMessage{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: userPrompt},
	}

	req := ChatCompletionRequest{
		Model:       c.model,
		Messages:    messages,
		Temperature: 0.3,
		MaxTokens:   2048,
		Stream:      true,
	}

	reqBody, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshaling request: %w", err)
	}

	url := fmt.Sprintf("%s/chat/completions", c.baseURL)
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	// Use a client without timeout for streaming
	client := &http.Client{}
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("sending request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("API error (status %d): %s", resp.StatusCode, string(body))
	}

	// Read SSE stream
	reader := bufio.NewReader(resp.Body)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("reading stream: %w", err)
		}

		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if !strings.HasPrefix(line, "data: ") {
			continue
		}

		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			return nil
		}

		var chunk ChatCompletionChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue // Skip malformed chunks
		}

		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			if err := callback(chunk.Choices[0].Delta.Content); err != nil {
				return err
			}
		}

		// Check for finish
		if len(chunk.Choices) > 0 && chunk.Choices[0].FinishReason != nil {
			return nil
		}
	}
}

// IsAvailable checks if the LLM endpoint is reachable
func (c *OpenAIClient) IsAvailable(ctx context.Context) bool {
	url := fmt.Sprintf("%s/models", c.baseURL)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return false
	}

	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	// Short timeout for availability check
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()

	return resp.StatusCode == http.StatusOK
}

// GetModel returns the configured model name
func (c *OpenAIClient) GetModel() string {
	return c.model
}

// SetModel changes the model
func (c *OpenAIClient) SetModel(model string) {
	c.model = model
}

// RoundRobinClient distributes requests across multiple OpenAI-compatible endpoints
type RoundRobinClient struct {
	clients []*OpenAIClient
	counter uint64
	model   string
}

// NewRoundRobinClient creates a client that load-balances across multiple endpoints
func NewRoundRobinClient(endpoints []string, model string, apiKey string, timeout time.Duration) *RoundRobinClient {
	clients := make([]*OpenAIClient, 0, len(endpoints))
	for _, endpoint := range endpoints {
		config := &OpenAIConfig{
			BaseURL: endpoint,
			APIKey:  apiKey,
			Model:   model,
			Timeout: timeout,
		}
		clients = append(clients, NewOpenAIClient(config))
	}

	return &RoundRobinClient{
		clients: clients,
		counter: 0,
		model:   model,
	}
}

// Complete sends a request to the next available endpoint
func (r *RoundRobinClient) Complete(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	if len(r.clients) == 0 {
		return "", fmt.Errorf("no endpoints configured")
	}

	// Atomic increment and modulo for round-robin
	idx := int(r.counter % uint64(len(r.clients)))
	r.counter++

	return r.clients[idx].Complete(ctx, systemPrompt, userPrompt)
}

// CompleteMessages sends a request to the next available endpoint
func (r *RoundRobinClient) CompleteMessages(ctx context.Context, messages []ChatMessage) (string, error) {
	if len(r.clients) == 0 {
		return "", fmt.Errorf("no endpoints configured")
	}

	idx := int(r.counter % uint64(len(r.clients)))
	r.counter++

	return r.clients[idx].CompleteMessages(ctx, messages)
}

// CompleteStream sends a streaming request to the next available endpoint
func (r *RoundRobinClient) CompleteStream(ctx context.Context, systemPrompt, userPrompt string, callback func(chunk string) error) error {
	if len(r.clients) == 0 {
		return fmt.Errorf("no endpoints configured")
	}

	idx := int(r.counter % uint64(len(r.clients)))
	r.counter++

	return r.clients[idx].CompleteStream(ctx, systemPrompt, userPrompt, callback)
}

// IsAvailable checks if at least one endpoint is available
func (r *RoundRobinClient) IsAvailable(ctx context.Context) bool {
	for _, client := range r.clients {
		if client.IsAvailable(ctx) {
			return true
		}
	}
	return false
}

// GetModel returns the configured model name
func (r *RoundRobinClient) GetModel() string {
	return r.model
}

// EndpointCount returns the number of configured endpoints
func (r *RoundRobinClient) EndpointCount() int {
	return len(r.clients)
}

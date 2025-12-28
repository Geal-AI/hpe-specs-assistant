package llm

// Config holds the LLM runtime configuration
type Config struct {
	// ModelPath is the path to the GGUF model file
	ModelPath string

	// ContextSize is the maximum context window size
	ContextSize int

	// MaxTokens is the maximum number of tokens to generate
	MaxTokens int

	// Temperature controls randomness (0.0 = deterministic, 1.0 = creative)
	Temperature float32

	// TopP is the nucleus sampling parameter
	TopP float32

	// TopK limits vocabulary to top K tokens
	TopK int

	// RepeatPenalty penalizes repeated tokens
	RepeatPenalty float32

	// Threads is the number of CPU threads to use
	Threads int

	// GPULayers is the number of layers to offload to GPU (0 = CPU only)
	GPULayers int

	// Seed for reproducibility (-1 = random)
	Seed int

	// BatchSize for prompt processing
	BatchSize int

	// RopeFreqBase for extended context
	RopeFreqBase float32

	// RopeFreqScale for extended context
	RopeFreqScale float32
}

// DefaultConfig returns a default LLM configuration
func DefaultConfig() *Config {
	return &Config{
		ContextSize:   8192,
		MaxTokens:     1024,
		Temperature:   0.7,
		TopP:          0.9,
		TopK:          40,
		RepeatPenalty: 1.1,
		Threads:       4,
		GPULayers:     0,
		Seed:          -1,
		BatchSize:     512,
		RopeFreqBase:  10000.0,
		RopeFreqScale: 1.0,
	}
}

// WithModelPath sets the model path
func (c *Config) WithModelPath(path string) *Config {
	c.ModelPath = path
	return c
}

// WithContextSize sets the context size
func (c *Config) WithContextSize(size int) *Config {
	c.ContextSize = size
	return c
}

// WithMaxTokens sets the max tokens
func (c *Config) WithMaxTokens(tokens int) *Config {
	c.MaxTokens = tokens
	return c
}

// WithTemperature sets the temperature
func (c *Config) WithTemperature(temp float32) *Config {
	c.Temperature = temp
	return c
}

// WithGPULayers sets the GPU layers
func (c *Config) WithGPULayers(layers int) *Config {
	c.GPULayers = layers
	return c
}

// WithThreads sets the number of threads
func (c *Config) WithThreads(threads int) *Config {
	c.Threads = threads
	return c
}

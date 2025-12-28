package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"hpe-specs/internal/docs"
	"hpe-specs/internal/embedded"
	"hpe-specs/internal/knowledge"
	"hpe-specs/internal/license"
	"hpe-specs/internal/llm"
	"hpe-specs/internal/pipeline"
	"hpe-specs/pkg/models"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
)

// Build information - set via ldflags at build time
var (
	Version   = "dev"
	GitCommit = "unknown"
	BuildTime = "unknown"
)

// LLMClient interface for both single and round-robin clients
type LLMClient interface {
	Complete(ctx context.Context, systemPrompt, userPrompt string) (string, error)
	CompleteStream(ctx context.Context, systemPrompt, userPrompt string, callback func(chunk string) error) error
	IsAvailable(ctx context.Context) bool
}

// ChatMessage represents a single message in a chat session
type ChatMessage struct {
	ID        string    `json:"id"`
	Role      string    `json:"role"` // "user" or "assistant"
	Content   string    `json:"content"`
	Timestamp time.Time `json:"timestamp"`
}

// ChatSession represents a chat session with history
type ChatSession struct {
	ID        string        `json:"id"`
	Title     string        `json:"title"`
	Messages  []ChatMessage `json:"messages"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
}

// ChatSessionStore manages chat sessions in memory (keyed by browser session ID)
type ChatSessionStore struct {
	sessions map[string]map[string]*ChatSession // browserSessionID -> chatSessionID -> ChatSession
	mu       sync.RWMutex
}

// NewChatSessionStore creates a new session store
func NewChatSessionStore() *ChatSessionStore {
	return &ChatSessionStore{
		sessions: make(map[string]map[string]*ChatSession),
	}
}

// GetSessions returns all sessions for a browser session
func (s *ChatSessionStore) GetSessions(browserSessionID string) []*ChatSession {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sessions := s.sessions[browserSessionID]
	if sessions == nil {
		return []*ChatSession{}
	}

	result := make([]*ChatSession, 0, len(sessions))
	for _, session := range sessions {
		result = append(result, session)
	}

	// Sort by updated_at descending
	sort.Slice(result, func(i, j int) bool {
		return result[i].UpdatedAt.After(result[j].UpdatedAt)
	})

	return result
}

// GetSession returns a specific session
func (s *ChatSessionStore) GetSession(browserSessionID, chatSessionID string) *ChatSession {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sessions := s.sessions[browserSessionID]
	if sessions == nil {
		return nil
	}
	return sessions[chatSessionID]
}

// CreateSession creates a new chat session
func (s *ChatSessionStore) CreateSession(browserSessionID string) *ChatSession {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.sessions[browserSessionID] == nil {
		s.sessions[browserSessionID] = make(map[string]*ChatSession)
	}

	session := &ChatSession{
		ID:        "ses_" + uuid.New().String()[:8],
		Title:     "New Chat",
		Messages:  []ChatMessage{},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	s.sessions[browserSessionID][session.ID] = session
	return session
}

// AddMessage adds a message to a session
func (s *ChatSessionStore) AddMessage(browserSessionID, chatSessionID string, role, content string) *ChatMessage {
	s.mu.Lock()
	defer s.mu.Unlock()

	sessions := s.sessions[browserSessionID]
	if sessions == nil {
		return nil
	}

	session := sessions[chatSessionID]
	if session == nil {
		return nil
	}

	msg := ChatMessage{
		ID:        "msg_" + uuid.New().String()[:8],
		Role:      role,
		Content:   content,
		Timestamp: time.Now(),
	}

	session.Messages = append(session.Messages, msg)
	session.UpdatedAt = time.Now()

	// Update title from first user message if still "New Chat"
	if session.Title == "New Chat" && role == "user" {
		title := content
		if len(title) > 50 {
			title = title[:47] + "..."
		}
		session.Title = title
	}

	return &msg
}

// DeleteSession deletes a session
func (s *ChatSessionStore) DeleteSession(browserSessionID, chatSessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	sessions := s.sessions[browserSessionID]
	if sessions == nil {
		return false
	}

	if _, exists := sessions[chatSessionID]; !exists {
		return false
	}

	delete(sessions, chatSessionID)
	return true
}

// App holds the application state
type App struct {
	index          *docs.Index
	analyzer       *pipeline.Analyzer
	llmManager     *llm.Manager
	llmClient      LLMClient // For external LLM (Ollama, etc.) - supports both single and round-robin
	promptBuilder  *pipeline.PromptBuilder
	llmEnabled     bool
	llmEndpoint    string // For logging
	llmModel       string // Model name for display
	knowledgeStore *knowledge.Store
	chatSessions   *ChatSessionStore
}

func main() {
	// Parse flags
	port := flag.Int("port", 8080, "HTTP server port")
	interactive := flag.Bool("i", false, "Interactive CLI mode")
	query := flag.String("q", "", "Single query mode")
	modelPath := flag.String("model", "", "Path to GGUF model file for local LLM")
	gpuLayers := flag.Int("gpu-layers", 0, "Number of layers to offload to GPU")
	threads := flag.Int("threads", 4, "Number of CPU threads for LLM")
	contextSize := flag.Int("context", 8192, "LLM context size")

	// External LLM flags (Ollama, llama-server, vLLM, OpenAI, etc.)
	llmEndpoint := flag.String("llm-endpoint", "", "External LLM endpoint URL (e.g., http://localhost:11434/v1)")
	llmEndpoints := flag.String("llm-endpoints", "", "Comma-separated list of LLM endpoints for round-robin load balancing")
	llmModel := flag.String("llm-model", "llama3.1", "Model name for external LLM")
	llmAPIKey := flag.String("llm-api-key", "", "API key for external LLM (optional)")
	flag.Parse()

	// Also check environment variables for LLM config
	if *llmEndpoint == "" {
		*llmEndpoint = os.Getenv("LLM_ENDPOINT")
	}
	if *llmEndpoints == "" {
		*llmEndpoints = os.Getenv("LLM_ENDPOINTS")
	}
	if *llmModel == "llama3.1" && os.Getenv("LLM_MODEL") != "" {
		*llmModel = os.Getenv("LLM_MODEL")
	}
	if *llmAPIKey == "" {
		*llmAPIKey = os.Getenv("LLM_API_KEY")
	}

	// Initialize the app
	app, err := NewApp(*modelPath, *gpuLayers, *threads, *contextSize, *llmEndpoint, *llmEndpoints, *llmModel, *llmAPIKey)
	if err != nil {
		log.Fatalf("Failed to initialize app: %v", err)
	}
	defer app.Shutdown()

	// Print stats
	stats := app.index.Stats()
	log.Printf("Loaded %d documents, %d sections, %d SKUs indexed",
		stats["documents"], stats["sections"], stats["skus"])
	log.Printf("Available models: %v", app.index.GetAllModels())

	if app.llmEnabled {
		log.Printf("LLM enabled: %s", app.llmEndpoint)
	} else {
		log.Printf("LLM not enabled (use -llm-endpoint or LLM_ENDPOINT env var)")
	}

	// Handle different modes
	if *query != "" {
		// Single query mode
		app.handleSingleQuery(*query)
		return
	}

	if *interactive {
		// Interactive CLI mode
		app.runInteractive()
		return
	}

	// HTTP server mode
	app.runServer(*port)
}

// NewApp creates a new application instance
func NewApp(modelPath string, gpuLayers, threads, contextSize int, llmEndpoint, llmEndpoints, llmModel, llmAPIKey string) (*App, error) {
	// Create index and load documents
	index := docs.NewIndex()
	if err := index.LoadFromFS(embedded.Specs, "specs"); err != nil {
		return nil, fmt.Errorf("loading specs: %w", err)
	}

	// Create prompt builder
	promptBuilder, err := pipeline.NewPromptBuilder(embedded.Prompts)
	if err != nil {
		return nil, fmt.Errorf("creating prompt builder: %w", err)
	}

	app := &App{
		index:         index,
		analyzer:      pipeline.NewAnalyzer(),
		promptBuilder: promptBuilder,
		llmEnabled:    false,
		chatSessions:  NewChatSessionStore(),
	}

	// Try to load knowledge store from license + .gealkb files
	if err := app.loadKnowledgeStore(); err != nil {
		log.Printf("Knowledge store not available: %v (continuing without it)", err)
	}

	// Priority 1: Round-robin multiple LLM endpoints
	if llmEndpoints != "" {
		endpoints := strings.Split(llmEndpoints, ",")
		for i := range endpoints {
			endpoints[i] = strings.TrimSpace(endpoints[i])
		}

		rrClient := llm.NewRoundRobinClient(endpoints, llmModel, llmAPIKey, 120*time.Second)

		// Check if at least one endpoint is available
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if rrClient.IsAvailable(ctx) {
			app.llmClient = rrClient
			app.llmEnabled = true
			app.llmEndpoint = fmt.Sprintf("round-robin %d endpoints (model: %s)", rrClient.EndpointCount(), llmModel)
			app.llmModel = llmModel
		} else {
			log.Printf("Warning: No round-robin LLM endpoints available, trying single endpoint")
		}
	}

	// Priority 2: Single external LLM endpoint (Ollama, llama-server, vLLM, OpenAI, etc.)
	if !app.llmEnabled && llmEndpoint != "" {
		config := &llm.OpenAIConfig{
			BaseURL: llmEndpoint,
			APIKey:  llmAPIKey,
			Model:   llmModel,
			Timeout: 120 * time.Second,
		}
		singleClient := llm.NewOpenAIClient(config)

		// Check if endpoint is available
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if singleClient.IsAvailable(ctx) {
			app.llmClient = singleClient
			app.llmEnabled = true
			app.llmEndpoint = fmt.Sprintf("%s (model: %s)", llmEndpoint, llmModel)
			app.llmModel = llmModel
		} else {
			log.Printf("Warning: LLM endpoint %s not available, continuing without LLM", llmEndpoint)
		}
	}

	// Priority 2: Local GGUF model via llama.cpp CLI (fallback)
	if !app.llmEnabled && modelPath != "" {
		config := llm.DefaultConfig().
			WithModelPath(modelPath).
			WithGPULayers(gpuLayers).
			WithThreads(threads).
			WithContextSize(contextSize)

		app.llmManager = llm.NewManager(config)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		if err := app.llmManager.Initialize(ctx); err != nil {
			log.Printf("Warning: Failed to initialize local LLM: %v", err)
			log.Printf("Continuing without LLM support")
		} else {
			app.llmEnabled = true
			app.llmEndpoint = fmt.Sprintf("local model: %s", modelPath)
			app.llmModel = modelPath // Use path as model name for local
		}
	}

	return app, nil
}

// Shutdown cleans up resources
func (app *App) Shutdown() {
	if app.llmManager != nil {
		app.llmManager.Shutdown()
	}
	if app.knowledgeStore != nil {
		app.knowledgeStore.Close()
	}
}

// loadKnowledgeStore loads knowledge from license + .gealkb files
func (app *App) loadKnowledgeStore() error {
	// Get license key from file or environment
	licenseKeyStr := os.Getenv("GEAL_LICENSE_KEY")
	licenseFile := os.Getenv("GEAL_LICENSE_FILE")
	if licenseFile == "" {
		// Try default locations
		for _, path := range []string{"license.key", "*.license"} {
			matches, _ := filepath.Glob(path)
			if len(matches) > 0 {
				licenseFile = matches[0]
				break
			}
		}
	}

	if licenseFile != "" && licenseKeyStr == "" {
		data, err := os.ReadFile(licenseFile)
		if err != nil {
			return fmt.Errorf("reading license file: %w", err)
		}
		licenseKeyStr = strings.TrimSpace(string(data))
	}

	if licenseKeyStr == "" {
		return fmt.Errorf("no license key provided (set GEAL_LICENSE_KEY or GEAL_LICENSE_FILE)")
	}

	// Get master key from file or environment
	masterKeyStr := os.Getenv("GEAL_MASTER_KEY")
	masterKeyFile := os.Getenv("GEAL_MASTER_KEY_FILE")
	if masterKeyFile == "" {
		if _, err := os.Stat("master.key"); err == nil {
			masterKeyFile = "master.key"
		}
	}

	var masterKeyBytes []byte
	if masterKeyFile != "" {
		data, err := os.ReadFile(masterKeyFile)
		if err != nil {
			return fmt.Errorf("reading master key file: %w", err)
		}
		// Master key file contains base64-encoded key
		masterKeyBytes, err = decodeBase64Key(strings.TrimSpace(string(data)))
		if err != nil {
			return fmt.Errorf("decoding master key: %w", err)
		}
	} else if masterKeyStr != "" {
		var err error
		masterKeyBytes, err = decodeBase64Key(masterKeyStr)
		if err != nil {
			return fmt.Errorf("decoding master key: %w", err)
		}
	}

	// Fallback to embedded master key (set at build time)
	if len(masterKeyBytes) == 0 {
		masterKeyBytes = license.GetEmbeddedMasterKey()
	}

	if len(masterKeyBytes) == 0 {
		return fmt.Errorf("no master key available (set GEAL_MASTER_KEY, GEAL_MASTER_KEY_FILE, or build with embedded key)")
	}

	// Parse and validate license
	licKey := license.LicenseKey(licenseKeyStr)
	lic, err := license.ParseWithMasterKey(licKey, masterKeyBytes)
	if err != nil {
		return fmt.Errorf("parsing license: %w", err)
	}

	if err := lic.Validate(); err != nil {
		return fmt.Errorf("license validation: %w", err)
	}

	log.Printf("License valid: %s (expires %s, %d days remaining)",
		lic.Customer, lic.ExpiresAt.Format("2006-01-02"), lic.DaysRemaining())

	// Derive data key from license
	dataKey := lic.DeriveDataKeyWithMaster(masterKeyBytes, "knowledge-pack")

	// Find knowledge packs
	kbDir := os.Getenv("GEAL_KNOWLEDGE_DIR")
	if kbDir == "" {
		kbDir = "."
	}

	matches, err := filepath.Glob(filepath.Join(kbDir, "*.gealkb"))
	if err != nil {
		return fmt.Errorf("finding knowledge packs: %w", err)
	}

	if len(matches) == 0 {
		return fmt.Errorf("no .gealkb files found in %s", kbDir)
	}

	// Learning file path
	learningPath := os.Getenv("GEAL_LEARNING_FILE")
	if learningPath == "" {
		learningPath = filepath.Join(kbDir, "learning.gealai")
	}

	// Create store
	store, err := knowledge.NewStore(knowledge.StoreConfig{
		KnowledgePaths: matches,
		LearningPath:   learningPath,
		DataKey:        dataKey,
		MaxEntries:     lic.MaxEntries,
	})
	if err != nil {
		return fmt.Errorf("creating knowledge store: %w", err)
	}

	app.knowledgeStore = store

	stats := store.Stats()
	log.Printf("Knowledge store loaded: %d packs, %d canonical Q&A, %d mismatch rules",
		stats["packs"], stats["canonical_qa"], stats["mismatch_rules"])

	return nil
}

// decodeBase64Key decodes a base64 encoded key
func decodeBase64Key(s string) ([]byte, error) {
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
	return nil, fmt.Errorf("invalid base64 encoding")
}

// handleSingleQuery processes a single query and prints results
func (app *App) handleSingleQuery(query string) {
	ctx := context.Background()
	result := app.processQuery(ctx, query)

	fmt.Println("\n=== Query Analysis ===")
	fmt.Printf("Models: %v\n", result.Analysis.TargetModels)
	fmt.Printf("Categories: %v\n", result.Analysis.Categories)
	fmt.Printf("Intent: %s\n", result.Analysis.Intent)
	fmt.Printf("Entities: %v\n", result.Analysis.Entities)
	fmt.Printf("Requires LLM: %v\n", result.Analysis.RequiresLLM)
	fmt.Printf("LLM Available: %v\n", app.llmEnabled)

	fmt.Println("\n=== Retrieved Sections ===")
	for i, s := range result.Sections {
		fmt.Printf("%d. [%.2f] %s > %s\n", i+1, s.Score, s.Section.DocumentID, s.Section.Heading)
		fmt.Printf("   Reason: %s\n", s.Reason)
		if len(s.Section.SKUs) > 0 {
			skuCount := min(5, len(s.Section.SKUs))
			fmt.Printf("   SKUs: %v\n", s.Section.SKUs[:skuCount])
		}
	}

	if result.Answer != "" {
		fmt.Println("\n=== Answer ===")
		fmt.Println(result.Answer)
	}

	if result.LLMUsed {
		fmt.Println("\n(Answer generated by LLM)")
	}
}

// QueryResult represents the full query processing result
type QueryResult struct {
	Analysis *models.QueryAnalysis
	Sections []*pipeline.ScoredSection
	Answer   string
	LLMUsed  bool
}

// processQuery processes a query and returns results
// Design principle: Accuracy over speed. Use LLM for all but the simplest queries.
func (app *App) processQuery(ctx context.Context, query string) *QueryResult {
	startTime := time.Now()

	// Analyze the query
	analysis := app.analyzer.Analyze(query)

	// Determine detected model for knowledge base lookup
	detectedModel := ""
	if len(analysis.TargetModels) > 0 {
		detectedModel = analysis.TargetModels[0]
	}

	result := &QueryResult{
		Analysis: analysis,
		LLMUsed:  false,
	}

	// === STEP 1: Check for MISMATCH RULES ONLY ===
	// These are critical corrections (e.g., "DDR4 on Gen12" -> "No, only DDR5")
	// Mismatch rules are authoritative and should always be returned immediately
	if app.knowledgeStore != nil {
		kbResult := app.knowledgeStore.Query(ctx, query, detectedModel)
		if kbResult.MismatchDetected {
			result.Answer = kbResult.Answer
			go app.knowledgeStore.RecordInteraction(query, kbResult.Answer, "mismatch",
				int(time.Since(startTime).Milliseconds()))

			retriever := pipeline.NewRetriever(app.index)
			result.Sections = retriever.Retrieve(analysis, 5)
			return result
		}
	}

	// === STEP 2: Retrieve relevant sections ===
	retriever := pipeline.NewRetriever(app.index)
	sections := retriever.Retrieve(analysis, 10)
	result.Sections = sections

	// === STEP 3: Determine if this is a SIMPLE lookup or COMPLEX query ===
	// Simple: Direct SKU lookup where we just need to return the row
	// Complex: Everything else - comparisons, explanations, recommendations, etc.
	isSimpleSKULookup := false
	for _, entity := range analysis.Entities {
		if entity.Type == models.EntitySKU {
			isSimpleSKULookup = true
			break
		}
	}

	// === STEP 4: Handle SIMPLE SKU lookups directly ===
	if isSimpleSKULookup && len(sections) > 0 {
		directAnswer := app.tryDirectAnswer(analysis, sections)
		if directAnswer != "" {
			result.Answer = directAnswer
			app.recordInteraction(query, detectedModel, analysis, "direct", directAnswer, startTime)
			return result
		}
	}

	// === STEP 5: Use LLM for ALL other queries ===
	// This is the key change: prioritize accuracy over speed
	// The LLM will synthesize a thoughtful answer from the retrieved sections
	if app.llmEnabled && len(sections) > 0 {
		llmAnswer, err := app.synthesizeWithLLM(ctx, query, analysis, sections)
		if err != nil {
			log.Printf("LLM synthesis error: %v", err)
			result.Answer = fmt.Sprintf("I found relevant sections but encountered an error generating a complete answer: %v\n\nPlease refer to the retrieved sections for details.", err)
		} else {
			result.Answer = llmAnswer
			result.LLMUsed = true
		}
		app.recordInteraction(query, detectedModel, analysis, "llm", result.Answer, startTime)
		return result
	}

	// === STEP 6: Fallback if LLM not available ===
	if len(sections) > 0 {
		if !app.llmEnabled {
			result.Answer = "I found relevant sections but LLM is not enabled for synthesis.\n\nSet LLM_ENDPOINT environment variable (e.g., http://localhost:11434/v1 for Ollama) to enable intelligent answers.\n\nRelevant sections found - see sources below."
		} else {
			result.Answer = "I found relevant sections. See the retrieved sections above for details."
		}
	} else {
		result.Answer = "I couldn't find relevant information for your query. Please try rephrasing or ask about a specific HPE ProLiant server model."
	}

	return result
}

// recordInteraction records an interaction for learning
func (app *App) recordInteraction(query, detectedModel string, analysis *models.QueryAnalysis, source, answer string, startTime time.Time) {
	if app.knowledgeStore == nil {
		return
	}

	go app.knowledgeStore.RecordInteraction(query, answer, source,
		int(time.Since(startTime).Milliseconds()))
}

// synthesizeWithLLM uses the LLM to generate an answer
func (app *App) synthesizeWithLLM(ctx context.Context, query string, analysis *models.QueryAnalysis, sections []*pipeline.ScoredSection) (string, error) {
	// Build the context from sections
	prompt := app.promptBuilder.BuildSynthesisPrompt(query, analysis.Intent, sections)

	// Build a more specific system prompt based on the query type
	systemPrompt := `You are an HPE ProLiant server configuration assistant. Your job is to DIRECTLY ANSWER the user's question.

CRITICAL RULES:
1. Read the question carefully and answer EXACTLY what was asked
2. If the question asks about differences or comparisons, focus on those specific differences
3. If the question mentions specific models (DL345, DL380, etc.), ensure you address ALL mentioned models
4. Base your answer ONLY on the provided documentation
5. If the documentation doesn't contain the answer, say so clearly
6. Be concise but complete - don't dump unrelated information
7. Use markdown formatting for clarity

COMMON MISTAKES TO AVOID:
- Don't return boot options when asked about memory
- Don't return network adapters when asked about processors  
- Don't answer about only one model when the question asks about multiple models
- Don't provide generic tables when a specific answer is needed`

	// Use external OpenAI-compatible client if available (Ollama, etc.)
	if app.llmClient != nil {
		answer, err := app.llmClient.Complete(ctx, systemPrompt, prompt)
		if err != nil {
			return "", fmt.Errorf("LLM completion: %w", err)
		}
		return strings.TrimSpace(answer), nil
	}

	// Fallback to local llama.cpp manager
	if app.llmManager != nil {
		// Estimate tokens and limit context if needed
		promptTokens := app.llmManager.TokenCount(prompt)
		if promptTokens > 6000 {
			// Reduce sections to fit context
			reducedSections := sections[:len(sections)/2]
			prompt = app.promptBuilder.BuildSynthesisPrompt(query, analysis.Intent, reducedSections)
		}

		answer, err := app.llmManager.Complete(ctx, prompt)
		if err != nil {
			return "", fmt.Errorf("local LLM completion: %w", err)
		}
		return strings.TrimSpace(answer), nil
	}

	return "", fmt.Errorf("no LLM backend available")
}

// tryDirectAnswer attempts to generate a direct answer without LLM
func (app *App) tryDirectAnswer(analysis *models.QueryAnalysis, sections []*pipeline.ScoredSection) string {
	// For SKU lookups, return the SKU details (highest priority)
	for _, entity := range analysis.Entities {
		if entity.Type == models.EntitySKU {
			for _, s := range sections {
				for _, table := range s.Section.Tables {
					row := findSKUInTable(table, entity.Value)
					if row != nil {
						return formatSKUDetails(table.Headers, row)
					}
				}
			}
			// SKU was searched but not found - return a clear "not found" message
			return fmt.Sprintf("SKU **%s** was not found in the available documentation.\n\nThis SKU may not exist, may be discontinued, or may not be supported on HPE ProLiant DL345 Gen12 or DL380 Gen12 servers.\n\nPlease verify the part number or contact HPE support for assistance.", entity.Value)
		}
	}

	// For list intent with tables, format the data
	if analysis.Intent == models.IntentList && len(sections) > 0 {
		return app.formatListAnswer(analysis, sections)
	}

	// For configure/lookup intents with good section matches, extract relevant content
	if (analysis.Intent == models.IntentConfigure || analysis.Intent == models.IntentLookup) && len(sections) > 0 {
		return app.formatDirectAnswer(analysis, sections)
	}

	return ""
}

// formatListAnswer creates a formatted list answer from sections with tables
func (app *App) formatListAnswer(analysis *models.QueryAnalysis, sections []*pipeline.ScoredSection) string {
	var sb strings.Builder

	// Build a title based on the query
	if len(analysis.TargetModels) > 0 {
		sb.WriteString(fmt.Sprintf("## %s Options\n\n", analysis.TargetModels[0]))
	} else {
		sb.WriteString("## Available Options\n\n")
	}

	tablesShown := 0
	for _, s := range sections {
		// Only show highly relevant sections
		if s.Score < 0.7 {
			continue
		}

		if len(s.Section.Tables) > 0 {
			for _, table := range s.Section.Tables {
				fmt.Fprintf(&sb, "### %s\n\n", s.Section.Heading)
				sb.WriteString(formatTable(table))
				sb.WriteString("\n")
				tablesShown++
				if tablesShown >= 3 {
					break
				}
			}
		}
		if tablesShown >= 3 {
			break
		}
	}

	if tablesShown == 0 {
		return "" // No tables to show
	}

	return sb.String()
}

// formatDirectAnswer creates a direct answer from section content
func (app *App) formatDirectAnswer(analysis *models.QueryAnalysis, sections []*pipeline.ScoredSection) string {
	var sb strings.Builder

	// Get the top relevant sections
	topSections := sections
	if len(topSections) > 3 {
		topSections = topSections[:3]
	}

	// Only use high-scoring sections
	relevantCount := 0
	for _, s := range topSections {
		if s.Score < 1.0 {
			continue
		}
		relevantCount++
	}

	if relevantCount == 0 {
		return ""
	}

	// Build answer with model context
	if len(analysis.TargetModels) > 0 {
		sb.WriteString(fmt.Sprintf("## %s Information\n\n", analysis.TargetModels[0]))
	}

	for _, s := range topSections {
		if s.Score < 1.0 {
			continue
		}

		fmt.Fprintf(&sb, "### %s\n\n", s.Section.Heading)

		// If there are tables, show them
		if len(s.Section.Tables) > 0 {
			for _, table := range s.Section.Tables {
				sb.WriteString(formatTable(table))
				sb.WriteString("\n")
			}
		} else if s.Section.PlainText != "" {
			// Show text content (truncated if long)
			text := s.Section.PlainText
			if len(text) > 800 {
				text = text[:800] + "..."
			}
			sb.WriteString(text)
			sb.WriteString("\n\n")
		}
	}

	if sb.Len() < 50 {
		return ""
	}

	return sb.String()
}

// formatTable formats a table as markdown
func formatTable(table *models.Table) string {
	if len(table.Headers) == 0 || len(table.Rows) == 0 {
		return ""
	}

	var sb strings.Builder

	// Header
	sb.WriteString("| ")
	sb.WriteString(strings.Join(table.Headers, " | "))
	sb.WriteString(" |\n")

	// Separator
	sb.WriteString("|")
	for range table.Headers {
		sb.WriteString("---|")
	}
	sb.WriteString("\n")

	// Rows (limit to 10)
	for i, row := range table.Rows {
		if i >= 10 {
			fmt.Fprintf(&sb, "... and %d more rows\n", len(table.Rows)-10)
			break
		}
		sb.WriteString("| ")
		sb.WriteString(strings.Join(row, " | "))
		sb.WriteString(" |\n")
	}

	return sb.String()
}

// findSKUInTable looks for a SKU in a table
func findSKUInTable(table *models.Table, sku string) []string {
	for _, row := range table.Rows {
		for _, cell := range row {
			if strings.Contains(cell, sku) {
				return row
			}
		}
	}
	return nil
}

// formatSKUDetails formats SKU details from table headers and row
func formatSKUDetails(headers []string, row []string) string {
	var sb strings.Builder
	sb.WriteString("**SKU Details:**\n\n")

	for i := 0; i < len(headers) && i < len(row); i++ {
		if row[i] != "" {
			fmt.Fprintf(&sb, "- **%s**: %s\n", headers[i], row[i])
		}
	}

	return sb.String()
}

// runInteractive runs the interactive CLI mode
func (app *App) runInteractive() {
	fmt.Println("HPE ProLiant Specs Assistant")
	fmt.Println("Type 'quit' to exit, 'models' to list available models")
	if app.llmEnabled {
		fmt.Println("LLM is enabled for complex queries")
	} else {
		fmt.Println("LLM is disabled (use -model flag to enable)")
	}
	fmt.Println()

	reader := make([]byte, 4096)
	ctx := context.Background()

	for {
		fmt.Print("> ")
		n, err := os.Stdin.Read(reader)
		if err != nil {
			break
		}

		query := strings.TrimSpace(string(reader[:n]))

		if query == "quit" || query == "exit" {
			break
		}

		if query == "models" {
			fmt.Println("Available models:", app.index.GetAllModels())
			continue
		}

		if query == "llm" {
			if app.llmEnabled {
				fmt.Println("LLM is enabled")
			} else {
				fmt.Println("LLM is disabled")
			}
			continue
		}

		if query == "" {
			continue
		}

		result := app.processQuery(ctx, query)

		fmt.Println("\n=== Answer ===")
		fmt.Println(result.Answer)
		if result.LLMUsed {
			fmt.Println("\n(Generated by LLM)")
		}
		fmt.Println()
	}
}

// runServer starts the HTTP server
func (app *App) runServer(port int) {
	r := chi.NewRouter()

	// Middleware
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(60 * time.Second)) // Increased for LLM
	r.Use(corsMiddleware)                       // Enable CORS for web clients

	// Routes
	r.Get("/health", app.handleHealth)
	r.Get("/ready", app.handleReady)
	r.Get("/version", app.handleVersion)

	// OpenAI-compatible API (for Lobe Chat, Open WebUI, etc.)
	r.Route("/v1", func(r chi.Router) {
		r.Get("/models", app.handleOpenAIModels)
		r.Post("/chat/completions", app.handleChatCompletions)
	})

	// Native API
	r.Route("/api/v1", func(r chi.Router) {
		r.Post("/query", app.handleQuery)
		r.Get("/models", app.handleModels)
		r.Get("/models/{model}", app.handleModel)
		r.Get("/models/{model}/sections", app.handleModelSections)
		r.Get("/sku/{sku}", app.handleSKU)

		// Chat session management (browser session ID passed in header)
		r.Get("/sessions", app.handleGetSessions)
		r.Post("/sessions", app.handleCreateSession)
		r.Get("/sessions/{sessionId}", app.handleGetSession)
		r.Delete("/sessions/{sessionId}", app.handleDeleteSession)
		r.Post("/sessions/{sessionId}/messages", app.handleAddMessage)
		r.Post("/sessions/{sessionId}/messages/stream", app.handleAddMessageStream)
	})

	// Serve embedded web UI
	webFS, err := fs.Sub(embedded.Web, "web")
	if err != nil {
		log.Fatalf("Failed to create web filesystem: %v", err)
	}

	// Serve index.html at root
	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		content, err := fs.ReadFile(webFS, "index.html")
		if err != nil {
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(content)
	})

	// Serve other static files
	fileServer := http.FileServer(http.FS(webFS))
	r.Handle("/static/*", http.StripPrefix("/static/", fileServer))

	addr := fmt.Sprintf(":%d", port)
	log.Printf("Starting server on %s", addr)
	log.Printf("Web UI: http://localhost%s", addr)
	log.Printf("OpenAI-compatible endpoint: POST /v1/chat/completions")
	log.Fatal(http.ListenAndServe(addr, r))
}

// corsMiddleware adds CORS headers for web clients
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")

		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// API Handlers

func (app *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}

func (app *App) handleReady(w http.ResponseWriter, r *http.Request) {
	status := map[string]any{
		"documents_loaded": len(app.index.Documents) > 0,
		"llm_enabled":      app.llmEnabled,
		"llm_model":        app.llmModel,
		"version": map[string]string{
			"version":    Version,
			"git_commit": GitCommit,
			"build_time": BuildTime,
		},
	}
	status["stats"] = app.index.Stats()

	if len(app.index.Documents) == 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
	} else {
		w.WriteHeader(http.StatusOK)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(status)
}

// handleVersion returns build version information
func (app *App) handleVersion(w http.ResponseWriter, r *http.Request) {
	info := map[string]string{
		"version":    Version,
		"git_commit": GitCommit,
		"build_time": BuildTime,
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(info)
}

type QueryRequest struct {
	Question  string              `json:"question"`
	SessionID string              `json:"session_id,omitempty"`
	Options   models.QueryOptions `json:"options,omitempty"`
}

type QueryResponse struct {
	ID           string                `json:"id"`
	Answer       string                `json:"answer"`
	Analysis     *models.QueryAnalysis `json:"analysis"`
	Sources      []SourceRef           `json:"sources"`
	LLMUsed      bool                  `json:"llm_used"`
	ProcessingMs int64                 `json:"processing_ms"`
}

type SourceRef struct {
	Document string   `json:"document"`
	Section  string   `json:"section"`
	Path     []string `json:"path"`
	Score    float64  `json:"score"`
}

func (app *App) handleQuery(w http.ResponseWriter, r *http.Request) {
	var req QueryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.Question == "" {
		http.Error(w, "Question is required", http.StatusBadRequest)
		return
	}

	start := time.Now()
	result := app.processQuery(r.Context(), req.Question)

	// Build response
	resp := QueryResponse{
		ID:           uuid.New().String(),
		Answer:       result.Answer,
		Analysis:     result.Analysis,
		Sources:      make([]SourceRef, 0, len(result.Sections)),
		LLMUsed:      result.LLMUsed,
		ProcessingMs: time.Since(start).Milliseconds(),
	}

	for _, s := range result.Sections {
		resp.Sources = append(resp.Sources, SourceRef{
			Document: s.Section.DocumentID,
			Section:  s.Section.Heading,
			Path:     s.Section.Path,
			Score:    s.Score,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func (app *App) handleModels(w http.ResponseWriter, r *http.Request) {
	models := app.index.GetAllModels()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string][]string{"models": models})
}

func (app *App) handleModel(w http.ResponseWriter, r *http.Request) {
	model := chi.URLParam(r, "model")
	doc := app.index.GetDocumentByModel(model)

	if doc == nil {
		http.Error(w, "Model not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"id":           doc.ID,
		"title":        doc.Title,
		"server_model": doc.ServerModel,
		"sections":     len(doc.AllSections),
		"skus":         len(doc.SKUIndex),
	})
}

func (app *App) handleModelSections(w http.ResponseWriter, r *http.Request) {
	model := chi.URLParam(r, "model")
	doc := app.index.GetDocumentByModel(model)

	if doc == nil {
		http.Error(w, "Model not found", http.StatusNotFound)
		return
	}

	type SectionSummary struct {
		ID         string   `json:"id"`
		Heading    string   `json:"heading"`
		Level      int      `json:"level"`
		Path       []string `json:"path"`
		Categories []string `json:"categories"`
		SKUCount   int      `json:"sku_count"`
		TableCount int      `json:"table_count"`
	}

	sections := make([]SectionSummary, 0, len(doc.AllSections))
	for _, s := range doc.AllSections {
		cats := make([]string, len(s.Categories))
		for i, c := range s.Categories {
			cats[i] = string(c)
		}

		sections = append(sections, SectionSummary{
			ID:         s.ID,
			Heading:    s.Heading,
			Level:      s.Level,
			Path:       s.Path,
			Categories: cats,
			SKUCount:   len(s.SKUs),
			TableCount: len(s.Tables),
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"sections": sections})
}

func (app *App) handleSKU(w http.ResponseWriter, r *http.Request) {
	sku := chi.URLParam(r, "sku")
	sections := app.index.GetSectionsBySKU(sku)

	if len(sections) == 0 {
		http.Error(w, "SKU not found", http.StatusNotFound)
		return
	}

	// Look for SKU in tables
	for _, section := range sections {
		for _, table := range section.Tables {
			row := findSKUInTable(table, sku)
			if row != nil {
				result := map[string]any{
					"sku":      sku,
					"section":  section.Heading,
					"document": section.DocumentID,
					"details":  make(map[string]string),
				}

				details := result["details"].(map[string]string)
				for i := 0; i < len(table.Headers) && i < len(row); i++ {
					if row[i] != "" {
						details[table.Headers[i]] = row[i]
					}
				}

				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(result)
				return
			}
		}
	}

	// SKU found but not in a table
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"sku":      sku,
		"sections": len(sections),
		"message":  "SKU found in document text but not in a structured table",
	})
}

// ============================================================================
// OpenAI-Compatible API (for Lobe Chat, Open WebUI, etc.)
// ============================================================================

// OpenAI API Types
type OpenAIChatRequest struct {
	Model       string          `json:"model"`
	Messages    []OpenAIMessage `json:"messages"`
	Temperature float64         `json:"temperature,omitempty"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
	Stream      bool            `json:"stream,omitempty"`
}

type OpenAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type OpenAIChatResponse struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []OpenAIChoice `json:"choices"`
	Usage   OpenAIUsage    `json:"usage"`
}

type OpenAIChoice struct {
	Index        int           `json:"index"`
	Message      OpenAIMessage `json:"message"`
	FinishReason string        `json:"finish_reason"`
}

type OpenAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type OpenAIModelList struct {
	Object string        `json:"object"`
	Data   []OpenAIModel `json:"data"`
}

type OpenAIModel struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

// handleOpenAIModels returns available models in OpenAI format
func (app *App) handleOpenAIModels(w http.ResponseWriter, r *http.Request) {
	response := OpenAIModelList{
		Object: "list",
		Data: []OpenAIModel{
			{
				ID:      "hpe-specs-assistant",
				Object:  "model",
				Created: time.Now().Unix(),
				OwnedBy: "hpe-specs",
			},
		},
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// handleChatCompletions handles OpenAI-compatible chat completions
func (app *App) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	var req OpenAIChatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error": {"message": "Invalid request body", "type": "invalid_request_error"}}`, http.StatusBadRequest)
		return
	}

	if len(req.Messages) == 0 {
		http.Error(w, `{"error": {"message": "Messages array is required", "type": "invalid_request_error"}}`, http.StatusBadRequest)
		return
	}

	// Extract the last user message as the query
	var query string
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			query = req.Messages[i].Content
			break
		}
	}

	if query == "" {
		http.Error(w, `{"error": {"message": "No user message found", "type": "invalid_request_error"}}`, http.StatusBadRequest)
		return
	}

	// Check for streaming request
	if req.Stream {
		app.handleStreamingCompletion(w, r, query)
		return
	}

	// Process the query
	result := app.processQuery(r.Context(), query)

	// Build response with sources footer
	answer := result.Answer
	if len(result.Sections) > 0 && answer != "" {
		answer += "\n\n---\n**Sources:**\n"
		for i, s := range result.Sections {
			if i >= 3 {
				break
			}
			answer += fmt.Sprintf("- %s > %s (score: %.2f)\n", s.Section.DocumentID, s.Section.Heading, s.Score)
		}
	}

	// Estimate token counts (rough approximation)
	promptTokens := len(query) / 4
	completionTokens := len(answer) / 4

	response := OpenAIChatResponse{
		ID:      "chatcmpl-" + uuid.New().String()[:8],
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   "hpe-specs-assistant",
		Choices: []OpenAIChoice{
			{
				Index: 0,
				Message: OpenAIMessage{
					Role:    "assistant",
					Content: answer,
				},
				FinishReason: "stop",
			},
		},
		Usage: OpenAIUsage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      promptTokens + completionTokens,
		},
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// handleStreamingCompletion handles streaming responses (SSE)
func (app *App) handleStreamingCompletion(w http.ResponseWriter, r *http.Request, query string) {
	// Set headers for SSE
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}

	// Process the query
	result := app.processQuery(r.Context(), query)

	// Build full answer with sources
	answer := result.Answer
	if len(result.Sections) > 0 && answer != "" {
		answer += "\n\n---\n**Sources:**\n"
		for i, s := range result.Sections {
			if i >= 3 {
				break
			}
			answer += fmt.Sprintf("- %s > %s\n", s.Section.DocumentID, s.Section.Heading)
		}
	}

	// Stream the response in chunks
	id := "chatcmpl-" + uuid.New().String()[:8]
	chunks := splitIntoChunks(answer, 50) // ~50 chars per chunk

	for _, chunk := range chunks {
		data := map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": time.Now().Unix(),
			"model":   "hpe-specs-assistant",
			"choices": []map[string]any{
				{
					"index": 0,
					"delta": map[string]string{
						"content": chunk,
					},
					"finish_reason": nil,
				},
			},
		}

		jsonData, _ := json.Marshal(data)
		fmt.Fprintf(w, "data: %s\n\n", jsonData)
		flusher.Flush()

		// Small delay to simulate streaming
		time.Sleep(10 * time.Millisecond)
	}

	// Send final chunk with finish_reason
	finalData := map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": time.Now().Unix(),
		"model":   "hpe-specs-assistant",
		"choices": []map[string]any{
			{
				"index":         0,
				"delta":         map[string]string{},
				"finish_reason": "stop",
			},
		},
	}
	jsonData, _ := json.Marshal(finalData)
	fmt.Fprintf(w, "data: %s\n\n", jsonData)
	fmt.Fprintf(w, "data: [DONE]\n\n")
	flusher.Flush()
}

// splitIntoChunks splits text into chunks of approximately n characters
func splitIntoChunks(text string, chunkSize int) []string {
	var chunks []string
	runes := []rune(text)

	for i := 0; i < len(runes); i += chunkSize {
		end := i + chunkSize
		if end > len(runes) {
			end = len(runes)
		}
		chunks = append(chunks, string(runes[i:end]))
	}

	return chunks
}

// ============================================================================
// Chat Session API Handlers
// ============================================================================

// getBrowserSessionID extracts the browser session ID from headers or creates one
func getBrowserSessionID(r *http.Request) string {
	// Check for session ID in header
	sessionID := r.Header.Get("X-Browser-Session-ID")
	if sessionID != "" {
		return sessionID
	}
	// Fallback to a default (client should always send this)
	return "default"
}

// handleGetSessions returns all chat sessions for a browser session
func (app *App) handleGetSessions(w http.ResponseWriter, r *http.Request) {
	browserSessionID := getBrowserSessionID(r)
	sessions := app.chatSessions.GetSessions(browserSessionID)

	// Return summary without full messages
	type SessionSummary struct {
		ID           string    `json:"id"`
		Title        string    `json:"title"`
		MessageCount int       `json:"message_count"`
		CreatedAt    time.Time `json:"created_at"`
		UpdatedAt    time.Time `json:"updated_at"`
	}

	summaries := make([]SessionSummary, len(sessions))
	for i, s := range sessions {
		summaries[i] = SessionSummary{
			ID:           s.ID,
			Title:        s.Title,
			MessageCount: len(s.Messages),
			CreatedAt:    s.CreatedAt,
			UpdatedAt:    s.UpdatedAt,
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"sessions": summaries})
}

// handleCreateSession creates a new chat session
func (app *App) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	browserSessionID := getBrowserSessionID(r)
	session := app.chatSessions.CreateSession(browserSessionID)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(session)
}

// handleGetSession returns a specific chat session with all messages
func (app *App) handleGetSession(w http.ResponseWriter, r *http.Request) {
	browserSessionID := getBrowserSessionID(r)
	chatSessionID := chi.URLParam(r, "sessionId")

	session := app.chatSessions.GetSession(browserSessionID, chatSessionID)
	if session == nil {
		http.Error(w, "Session not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(session)
}

// handleDeleteSession deletes a chat session
func (app *App) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	browserSessionID := getBrowserSessionID(r)
	chatSessionID := chi.URLParam(r, "sessionId")

	if !app.chatSessions.DeleteSession(browserSessionID, chatSessionID) {
		http.Error(w, "Session not found", http.StatusNotFound)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// handleAddMessage adds a message to a session and optionally processes it
type AddMessageRequest struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Process bool   `json:"process"` // If true and role is "user", process and add assistant response
}

func (app *App) handleAddMessage(w http.ResponseWriter, r *http.Request) {
	browserSessionID := getBrowserSessionID(r)
	chatSessionID := chi.URLParam(r, "sessionId")

	var req AddMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.Content == "" {
		http.Error(w, "Content is required", http.StatusBadRequest)
		return
	}

	// Add the user message
	userMsg := app.chatSessions.AddMessage(browserSessionID, chatSessionID, req.Role, req.Content)
	if userMsg == nil {
		http.Error(w, "Session not found", http.StatusNotFound)
		return
	}

	response := map[string]any{
		"user_message": userMsg,
	}

	// If process is true and this is a user message, process it and add assistant response
	if req.Process && req.Role == "user" {
		result := app.processQuery(r.Context(), req.Content)

		// Build answer with sources
		answer := result.Answer
		if len(result.Sections) > 0 && answer != "" {
			answer += "\n\n---\n**Sources:**\n"
			for i, s := range result.Sections {
				if i >= 3 {
					break
				}
				answer += fmt.Sprintf("- %s > %s (score: %.2f)\n", s.Section.DocumentID, s.Section.Heading, s.Score)
			}
		}

		assistantMsg := app.chatSessions.AddMessage(browserSessionID, chatSessionID, "assistant", answer)
		response["assistant_message"] = assistantMsg
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// handleAddMessageStream adds a message and streams the response with status updates
func (app *App) handleAddMessageStream(w http.ResponseWriter, r *http.Request) {
	browserSessionID := getBrowserSessionID(r)
	chatSessionID := chi.URLParam(r, "sessionId")

	var req AddMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.Content == "" {
		http.Error(w, "Content is required", http.StatusBadRequest)
		return
	}

	// Set headers for SSE
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}

	// Helper to send SSE event
	sendEvent := func(eventType string, data map[string]any) {
		jsonData, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, jsonData)
		flusher.Flush()
	}

	// Add the user message
	userMsg := app.chatSessions.AddMessage(browserSessionID, chatSessionID, req.Role, req.Content)
	if userMsg == nil {
		sendEvent("error", map[string]any{"message": "Session not found"})
		return
	}

	sendEvent("user_message", map[string]any{"message": userMsg})

	// If process is true and this is a user message, process with status updates
	if req.Process && req.Role == "user" {
		// Step 1: Analyzing query
		sendEvent("status", map[string]any{"step": "analyzing", "message": "Analyzing query..."})

		analysis := app.analyzer.Analyze(req.Content)

		// Determine detected model for knowledge base lookup
		detectedModel := ""
		if len(analysis.TargetModels) > 0 {
			detectedModel = analysis.TargetModels[0]
		}

		// Step 2: Check knowledge base for mismatch rules
		sendEvent("status", map[string]any{"step": "checking_rules", "message": "Checking configuration rules..."})

		var answer string
		var sections []*pipeline.ScoredSection
		llmUsed := false

		if app.knowledgeStore != nil {
			kbResult := app.knowledgeStore.Query(r.Context(), req.Content, detectedModel)
			if kbResult.MismatchDetected {
				answer = kbResult.Answer
				retriever := pipeline.NewRetriever(app.index)
				sections = retriever.Retrieve(analysis, 5)
				sendEvent("status", map[string]any{"step": "rule_matched", "message": "Configuration rule matched"})
			}
		}

		// Step 3: Retrieve relevant documentation
		if answer == "" {
			sendEvent("status", map[string]any{"step": "retrieving", "message": "Searching documentation..."})

			retriever := pipeline.NewRetriever(app.index)
			sections = retriever.Retrieve(analysis, 10)

			// Step 4: Check for simple lookups or use LLM with streaming
			if app.llmEnabled && app.llmClient != nil {
				sendEvent("status", map[string]any{"step": "generating", "message": "Generating response..."})

				// Build prompt for LLM
				prompt := app.promptBuilder.BuildSynthesisPrompt(req.Content, analysis.Intent, sections)
				systemPrompt := `You are an HPE ProLiant server configuration assistant. Your job is to DIRECTLY ANSWER the user's question.

CRITICAL RULES:
1. Read the question carefully and answer EXACTLY what was asked
2. If the question asks about differences or comparisons, focus on those specific differences
3. If the question mentions specific models (DL345, DL380, etc.), ensure you address ALL mentioned models
4. Base your answer ONLY on the provided documentation
5. If the documentation doesn't contain the answer, say so clearly
6. Be concise but complete - don't dump unrelated information
7. Use markdown formatting for clarity
8. When listing SKUs, include the SKU number AND description for each item
9. If the user's question is vague (e.g., "list SKUs" without specifying a category), list the available categories and ask them to be more specific

AVAILABLE CATEGORIES for SKUs:
- Processors (Intel Xeon 6xxx series)
- Memory (DDR5 RDIMMs)
- Storage (NVMe, SAS, SATA drives)
- Network adapters
- GPU/Accelerators
- Power supplies
- Fans and cooling
- Cables and accessories

COMMON MISTAKES TO AVOID:
- Don't return boot options when asked about memory
- Don't return network adapters when asked about processors  
- Don't answer about only one model when the question asks about multiple models
- Don't provide generic tables when a specific answer is needed
- Don't list only a few SKUs when more are available in the documentation`

				// Use streaming LLM response
				var streamedContent strings.Builder
				chunkIndex := 0

				err := app.llmClient.CompleteStream(r.Context(), systemPrompt, prompt, func(chunk string) error {
					streamedContent.WriteString(chunk)
					sendEvent("content", map[string]any{
						"chunk": chunk,
						"index": chunkIndex,
						"total": -1, // Unknown total for streaming
					})
					chunkIndex++
					return nil
				})

				if err == nil && streamedContent.Len() > 0 {
					answer = strings.TrimSpace(streamedContent.String())
					llmUsed = true
				}
			}

			// Fallback to direct answer if LLM not available or failed
			if answer == "" {
				sendEvent("status", map[string]any{"step": "formatting", "message": "Formatting response..."})
				answer = app.tryDirectAnswer(analysis, sections)

				// Stream non-LLM answer in chunks
				if answer != "" {
					chunks := splitIntoChunks(answer, 100)
					for i, chunk := range chunks {
						sendEvent("content", map[string]any{
							"chunk": chunk,
							"index": i,
							"total": len(chunks),
						})
					}
				}
			}
		} else {
			// Stream mismatch rule answer
			chunks := splitIntoChunks(answer, 100)
			for i, chunk := range chunks {
				sendEvent("content", map[string]any{
					"chunk": chunk,
					"index": i,
					"total": len(chunks),
				})
			}
		}

		// Add sources footer (stream it too)
		if len(sections) > 0 && answer != "" {
			sourcesText := "\n\n---\n**Sources:**\n"
			for i, s := range sections {
				if i >= 3 {
					break
				}
				sourcesText += fmt.Sprintf("- %s > %s (score: %.2f)\n", s.Section.DocumentID, s.Section.Heading, s.Score)
			}
			answer += sourcesText
			sendEvent("content", map[string]any{
				"chunk": sourcesText,
				"index": -1,
				"total": -1,
			})
		}

		// Handle empty answer
		if answer == "" {
			answer = "I couldn't find specific information to answer your question. Please try rephrasing or ask about a specific HPE ProLiant server model, component, or SKU."
			sendEvent("content", map[string]any{
				"chunk": answer,
				"index": 0,
				"total": 1,
			})
		}

		// Add assistant message to session (with full content)
		assistantMsg := app.chatSessions.AddMessage(browserSessionID, chatSessionID, "assistant", answer)

		// Send completion event
		sendEvent("complete", map[string]any{
			"message":  assistantMsg,
			"llm_used": llmUsed,
		})
	}

	// Send done event
	sendEvent("done", map[string]any{})
}

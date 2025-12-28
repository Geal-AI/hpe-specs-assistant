package models

// Intent represents the user's query intent
type Intent string

const (
	IntentLookup    Intent = "lookup"    // Find specific info
	IntentCompare   Intent = "compare"   // Compare models/options
	IntentConfigure Intent = "configure" // Check compatibility
	IntentRecommend Intent = "recommend" // Best option for use case
	IntentList      Intent = "list"      // List all options
	IntentExplain   Intent = "explain"   // Explain concept
)

// EntityType represents the type of extracted entity
type EntityType string

const (
	EntitySKU      EntityType = "sku"
	EntityCapacity EntityType = "capacity"
	EntitySpeed    EntityType = "speed"
	EntityModel    EntityType = "model"
	EntityCores    EntityType = "cores"
	EntityWattage  EntityType = "wattage"
)

// Entity represents an extracted entity from a query
type Entity struct {
	Type  EntityType // Type of entity
	Value string     // Raw value
	Unit  string     // Unit if applicable (GB, TB, MHz, etc.)
}

// QueryAnalysis represents the analysis of a user query
type QueryAnalysis struct {
	OriginalQuery string     // The original query text
	TargetModels  []string   // Server models to search (e.g., "DL380 Gen12")
	Categories    []Category // Relevant categories
	Intent        Intent     // Detected intent
	Entities      []Entity   // Extracted entities (SKUs, capacities, etc.)
	Clarification string     // Question to ask if ambiguous
	Confidence    float32    // Analysis confidence (0-1)
	RequiresLLM   bool       // Whether LLM is needed for answer
	WantsSKUList  bool       // Whether user wants to list/see SKUs (triggers table-rich retrieval)
}

// Query represents a user query request
type Query struct {
	ID        string       // Unique query ID
	Question  string       // The question text
	SessionID string       // Optional session ID for context
	Options   QueryOptions // Query options
}

// QueryOptions contains optional query parameters
type QueryOptions struct {
	Models         []string // Limit to specific models
	MaxTokens      int      // Max tokens for response
	IncludeSources bool     // Include source references
}

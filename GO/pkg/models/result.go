package models

import "time"

// Source represents a source reference for an answer
type Source struct {
	Model   string   // Server model
	Section string   // Section heading
	Path    []string // Full path to section
}

// RelatedSKU represents a SKU mentioned in the answer
type RelatedSKU struct {
	SKU         string   // SKU number
	Description string   // SKU description
	Category    Category // SKU category
}

// QueryResult represents the result of a query
type QueryResult struct {
	ID           string       // Query ID
	Answer       string       // The generated answer
	Sources      []Source     // Source references
	RelatedSKUs  []RelatedSKU // SKUs mentioned
	Warnings     []string     // Any warnings or caveats
	ProcessingMs int64        // Processing time in milliseconds
	Timestamp    time.Time    // When the query was processed
}

// NewQueryResult creates a new query result with the given ID
func NewQueryResult(id string) *QueryResult {
	return &QueryResult{
		ID:          id,
		Sources:     make([]Source, 0),
		RelatedSKUs: make([]RelatedSKU, 0),
		Warnings:    make([]string, 0),
		Timestamp:   time.Now(),
	}
}

// RuleViolation represents a configuration rule violation
type RuleViolation struct {
	RuleID       string   // Rule identifier
	Description  string   // Rule description
	Severity     string   // error, warning, info
	AffectedSKUs []string // SKUs involved
}

// ValidationResult represents the result of a configuration validation
type ValidationResult struct {
	Valid      bool            // Whether the configuration is valid
	Violations []RuleViolation // List of rule violations
	Warnings   []string        // Non-blocking warnings
}

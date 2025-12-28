package learning

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// KnowledgeBase provides fast lookups for canonical Q&A and learning
type KnowledgeBase struct {
	db          *sql.DB
	modelFacts  map[string]*ModelFacts
	mismatchReg []*MismatchRule
	mu          sync.RWMutex

	// Async learning channel
	learnChan chan *LearnRequest
}

// ModelFacts contains static knowledge about a server model
type ModelFacts struct {
	ModelName            string
	ProcessorBrand       string // "AMD" or "Intel"
	ProcessorFamily      string // "EPYC" or "Xeon"
	ProcessorGeneration  string // "Turin", "Granite Rapids", etc.
	MaxProcessors        int
	MemoryType           string // "DDR5"
	MaxMemoryTB          float64
	ManagementController string // "iLO7"
	FormFactor           string // "1U", "2U"
	PCIeGeneration       int
}

// MismatchRule detects incorrect assumptions in queries
type MismatchRule struct {
	ID                int
	RuleName          string
	TriggerPattern    *regexp.Regexp
	AppliesToModel    string
	CorrectionType    string
	CorrectionMessage string
	Priority          int
}

// CanonicalAnswer represents a verified Q&A pair
type CanonicalAnswer struct {
	ID                 int
	QuestionNormalized string
	Category           string
	ModelScope         string
	AnswerText         string
	AnswerSource       string
	Confidence         float64
	HitCount           int
}

// LearnRequest captures an interaction for async learning
type LearnRequest struct {
	SessionID        string
	QuestionOriginal string
	DetectedModel    string
	DetectedCategory string
	DetectedIntent   string
	AnswerSource     string // "canonical", "llm", "mismatch", "not_found"
	AnswerText       string
	ResponseTimeMS   int
	LLMTokensUsed    int
	Timestamp        time.Time
}

// QueryResult represents the result of a knowledge lookup
type QueryResult struct {
	Found            bool
	Source           string // "canonical", "mismatch", "model_facts"
	Answer           string
	Confidence       float64
	MismatchDetected bool
	MismatchType     string
	SuggestedModel   string
	RequiresLLM      bool
	CanonicalID      int
}

// NewKnowledgeBase creates a new knowledge base from a learning.db file
func NewKnowledgeBase(dbPath string) (*KnowledgeBase, error) {
	db, err := sql.Open("sqlite", dbPath+"?mode=ro&cache=shared")
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}

	// Enable WAL mode for better concurrency
	db.SetMaxOpenConns(1)

	kb := &KnowledgeBase{
		db:         db,
		modelFacts: make(map[string]*ModelFacts),
		learnChan:  make(chan *LearnRequest, 100),
	}

	// Load static data into memory
	if err := kb.loadModelFacts(); err != nil {
		return nil, fmt.Errorf("loading model facts: %w", err)
	}

	if err := kb.loadMismatchRules(); err != nil {
		return nil, fmt.Errorf("loading mismatch rules: %w", err)
	}

	// Start async learning worker
	go kb.learningWorker()

	return kb, nil
}

// Close closes the database connection
func (kb *KnowledgeBase) Close() error {
	close(kb.learnChan)
	return kb.db.Close()
}

// loadModelFacts loads model facts into memory for fast access
func (kb *KnowledgeBase) loadModelFacts() error {
	rows, err := kb.db.Query(`
		SELECT model_name, processor_brand, processor_family, processor_generation,
		       max_processors, memory_type, max_memory_tb, management_controller,
		       form_factor, pcie_generation
		FROM model_facts
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var mf ModelFacts
		var procGen, maxMem, formFactor sql.NullString
		var pcieGen sql.NullInt64

		err := rows.Scan(&mf.ModelName, &mf.ProcessorBrand, &mf.ProcessorFamily,
			&procGen, &mf.MaxProcessors, &mf.MemoryType, &maxMem,
			&mf.ManagementController, &formFactor, &pcieGen)
		if err != nil {
			return err
		}

		if procGen.Valid {
			mf.ProcessorGeneration = procGen.String
		}
		if maxMem.Valid {
			fmt.Sscanf(maxMem.String, "%f", &mf.MaxMemoryTB)
		}
		if formFactor.Valid {
			mf.FormFactor = formFactor.String
		}
		if pcieGen.Valid {
			mf.PCIeGeneration = int(pcieGen.Int64)
		}

		kb.modelFacts[mf.ModelName] = &mf
		// Also index by short name (e.g., "DL345" -> "DL345 Gen12")
		shortName := strings.Split(mf.ModelName, " ")[0]
		kb.modelFacts[shortName] = &mf
	}

	return rows.Err()
}

// loadMismatchRules loads mismatch detection rules
func (kb *KnowledgeBase) loadMismatchRules() error {
	rows, err := kb.db.Query(`
		SELECT id, rule_name, trigger_pattern, applies_to_model, 
		       correction_type, correction_message, priority
		FROM mismatch_rules
		WHERE enabled = 1
		ORDER BY priority DESC
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var mr MismatchRule
		var pattern string
		var appliesToModel sql.NullString

		err := rows.Scan(&mr.ID, &mr.RuleName, &pattern, &appliesToModel,
			&mr.CorrectionType, &mr.CorrectionMessage, &mr.Priority)
		if err != nil {
			return err
		}

		// Compile the regex pattern
		re, err := regexp.Compile("(?i)" + pattern)
		if err != nil {
			continue // Skip invalid patterns
		}
		mr.TriggerPattern = re

		if appliesToModel.Valid {
			mr.AppliesToModel = appliesToModel.String
		}

		kb.mismatchReg = append(kb.mismatchReg, &mr)
	}

	return rows.Err()
}

// GetModelFacts returns facts about a server model
func (kb *KnowledgeBase) GetModelFacts(model string) *ModelFacts {
	kb.mu.RLock()
	defer kb.mu.RUnlock()

	// Try exact match first
	if mf, ok := kb.modelFacts[model]; ok {
		return mf
	}

	// Try uppercase
	if mf, ok := kb.modelFacts[strings.ToUpper(model)]; ok {
		return mf
	}

	// Try extracting model name (e.g., "DL345" from "dl345gen12")
	model = strings.ToUpper(model)
	for key, mf := range kb.modelFacts {
		if strings.Contains(model, strings.ToUpper(strings.Split(key, " ")[0])) {
			return mf
		}
	}

	return nil
}

// CheckMismatch checks if the query contains any mismatched assumptions
func (kb *KnowledgeBase) CheckMismatch(query string, detectedModel string) *MismatchRule {
	kb.mu.RLock()
	defer kb.mu.RUnlock()

	queryLower := strings.ToLower(query)

	for _, rule := range kb.mismatchReg {
		// Check if rule applies to this model
		if rule.AppliesToModel != "" && rule.AppliesToModel != detectedModel {
			continue
		}

		if rule.TriggerPattern.MatchString(queryLower) {
			return rule
		}
	}

	return nil
}

// LookupCanonical attempts to find a canonical answer for the query
func (kb *KnowledgeBase) LookupCanonical(ctx context.Context, query string, model string) (*CanonicalAnswer, error) {
	normalized := normalizeQuestion(query)

	// Try exact match first
	var ca CanonicalAnswer
	var modelScope sql.NullString

	err := kb.db.QueryRowContext(ctx, `
		SELECT id, question_normalized, category, model_scope, 
		       answer_text, answer_source, confidence, hit_count
		FROM canonical_questions
		WHERE question_normalized = ?
		  AND (model_scope IS NULL OR model_scope = ?)
		ORDER BY confidence DESC, hit_count DESC
		LIMIT 1
	`, normalized, model).Scan(
		&ca.ID, &ca.QuestionNormalized, &ca.Category, &modelScope,
		&ca.AnswerText, &ca.AnswerSource, &ca.Confidence, &ca.HitCount,
	)

	if err == sql.ErrNoRows {
		// Try fuzzy match using LIKE
		return kb.fuzzyLookup(ctx, normalized, model)
	}
	if err != nil {
		return nil, err
	}

	if modelScope.Valid {
		ca.ModelScope = modelScope.String
	}

	// Update hit count asynchronously
	go kb.incrementHitCount(ca.ID)

	return &ca, nil
}

// fuzzyLookup tries to find similar questions
func (kb *KnowledgeBase) fuzzyLookup(ctx context.Context, normalized string, model string) (*CanonicalAnswer, error) {
	// Extract key terms for matching
	terms := extractKeyTerms(normalized)
	if len(terms) == 0 {
		return nil, nil
	}

	// Build LIKE conditions for key terms
	var conditions []string
	var args []interface{}
	for _, term := range terms {
		conditions = append(conditions, "question_normalized LIKE ?")
		args = append(args, "%"+term+"%")
	}
	args = append(args, model)

	query := fmt.Sprintf(`
		SELECT id, question_normalized, category, model_scope,
		       answer_text, answer_source, confidence, hit_count
		FROM canonical_questions
		WHERE (%s)
		  AND (model_scope IS NULL OR model_scope = ?)
		ORDER BY confidence DESC, hit_count DESC
		LIMIT 1
	`, strings.Join(conditions, " AND "))

	var ca CanonicalAnswer
	var modelScope sql.NullString

	err := kb.db.QueryRowContext(ctx, query, args...).Scan(
		&ca.ID, &ca.QuestionNormalized, &ca.Category, &modelScope,
		&ca.AnswerText, &ca.AnswerSource, &ca.Confidence, &ca.HitCount,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if modelScope.Valid {
		ca.ModelScope = modelScope.String
	}

	// Reduce confidence for fuzzy matches
	ca.Confidence *= 0.8

	return &ca, nil
}

// Query performs a comprehensive knowledge lookup
func (kb *KnowledgeBase) Query(ctx context.Context, query string, detectedModel string) *QueryResult {
	result := &QueryResult{RequiresLLM: true}

	// Step 1: Check for mismatches first
	if rule := kb.CheckMismatch(query, detectedModel); rule != nil {
		result.Found = true
		result.Source = "mismatch"
		result.Answer = rule.CorrectionMessage
		result.MismatchDetected = true
		result.MismatchType = rule.CorrectionType
		result.Confidence = 1.0
		result.RequiresLLM = false
		return result
	}

	// Step 2: Try canonical lookup
	ca, err := kb.LookupCanonical(ctx, query, detectedModel)
	if err == nil && ca != nil && ca.Confidence >= 0.7 {
		result.Found = true
		result.Source = "canonical"
		result.Answer = ca.AnswerText
		result.Confidence = ca.Confidence
		result.CanonicalID = ca.ID
		result.RequiresLLM = false
		return result
	}

	// Step 3: Check if we can answer from model facts
	if facts := kb.GetModelFacts(detectedModel); facts != nil {
		// Some questions can be answered directly from facts
		answer := kb.answerFromFacts(query, facts)
		if answer != "" {
			result.Found = true
			result.Source = "model_facts"
			result.Answer = answer
			result.Confidence = 1.0
			result.RequiresLLM = false
			return result
		}
	}

	// Step 4: Requires LLM
	return result
}

// answerFromFacts tries to answer common questions directly from model facts
func (kb *KnowledgeBase) answerFromFacts(query string, facts *ModelFacts) string {
	queryLower := strings.ToLower(query)

	// Processor type questions
	if strings.Contains(queryLower, "processor") || strings.Contains(queryLower, "cpu") {
		if strings.Contains(queryLower, "what") || strings.Contains(queryLower, "which") {
			return fmt.Sprintf("The %s uses **%s %s** processors (%s).",
				facts.ModelName, facts.ProcessorBrand, facts.ProcessorFamily, facts.ProcessorGeneration)
		}
		if strings.Contains(queryLower, "how many") || strings.Contains(queryLower, "max") {
			if facts.MaxProcessors == 1 {
				return fmt.Sprintf("The %s is a **single-socket (1P)** server. It supports only 1 processor.", facts.ModelName)
			}
			return fmt.Sprintf("The %s is a **dual-socket (2P)** server. It supports up to %d processors.",
				facts.ModelName, facts.MaxProcessors)
		}
	}

	// Memory type questions
	if strings.Contains(queryLower, "memory") || strings.Contains(queryLower, "ddr") || strings.Contains(queryLower, "ram") {
		if strings.Contains(queryLower, "type") || strings.Contains(queryLower, "what") {
			return fmt.Sprintf("The %s uses **%s** memory. DDR4 is not compatible with Gen12 servers.",
				facts.ModelName, facts.MemoryType)
		}
		if strings.Contains(queryLower, "ddr4") {
			return fmt.Sprintf("**No**, the %s only supports **DDR5** memory. DDR4 is not compatible with Gen12 servers.",
				facts.ModelName)
		}
	}

	// iLO questions
	if strings.Contains(queryLower, "ilo") || strings.Contains(queryLower, "management") {
		if strings.Contains(queryLower, "ilo6") || strings.Contains(queryLower, "ilo 6") {
			return fmt.Sprintf("The %s does **not** use iLO6. Gen12 servers use **%s**. iLO6 was used in Gen10/Gen11 servers.",
				facts.ModelName, facts.ManagementController)
		}
		return fmt.Sprintf("The %s uses **%s** (Integrated Lights-Out 7).", facts.ModelName, facts.ManagementController)
	}

	// Form factor questions
	if strings.Contains(queryLower, "form factor") || strings.Contains(queryLower, "1u") || strings.Contains(queryLower, "2u") {
		return fmt.Sprintf("The %s is a **%s** rack server.", facts.ModelName, facts.FormFactor)
	}

	return ""
}

// RecordInteraction queues an interaction for learning
func (kb *KnowledgeBase) RecordInteraction(req *LearnRequest) {
	select {
	case kb.learnChan <- req:
	default:
		// Channel full, drop the request
	}
}

// learningWorker processes learning requests asynchronously
func (kb *KnowledgeBase) learningWorker() {
	// Open a write connection for the worker
	dbPath := "learning.db?mode=rwc"
	writeDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return
	}
	defer writeDB.Close()

	for req := range kb.learnChan {
		kb.processLearning(writeDB, req)
	}
}

// processLearning stores an interaction and analyzes for learning opportunities
func (kb *KnowledgeBase) processLearning(db *sql.DB, req *LearnRequest) {
	normalized := normalizeQuestion(req.QuestionOriginal)

	_, err := db.Exec(`
		INSERT INTO learned_interactions
		(session_id, question_original, question_normalized, detected_model,
		 detected_category, detected_intent, answer_source, answer_text,
		 response_time_ms, llm_tokens_used, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		req.SessionID, req.QuestionOriginal, normalized, req.DetectedModel,
		req.DetectedCategory, req.DetectedIntent, req.AnswerSource, req.AnswerText,
		req.ResponseTimeMS, req.LLMTokensUsed, req.Timestamp,
	)

	if err != nil {
		// Log error but don't fail
		return
	}

	// If this was an LLM response, check if it should be promoted to canonical
	if req.AnswerSource == "llm" {
		kb.checkPromotionCandidate(db, normalized, req.AnswerText)
	}
}

// checkPromotionCandidate checks if a question has been asked enough to promote
func (kb *KnowledgeBase) checkPromotionCandidate(db *sql.DB, normalized, answer string) {
	var count int
	err := db.QueryRow(`
		SELECT COUNT(*) FROM learned_interactions
		WHERE question_normalized = ? AND answer_source = 'llm'
	`, normalized).Scan(&count)

	if err != nil || count < 3 {
		return
	}

	// TODO: In production, this could trigger an async LLM call to verify
	// and clean up the answer before promoting to canonical
}

// incrementHitCount updates the hit count for a canonical question
func (kb *KnowledgeBase) incrementHitCount(id int) {
	// This runs async, so we open our own connection
	db, err := sql.Open("sqlite", "learning.db?mode=rwc")
	if err != nil {
		return
	}
	defer db.Close()

	db.Exec(`
		UPDATE canonical_questions 
		SET hit_count = hit_count + 1, last_hit_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, id)
}

// normalizeQuestion normalizes a question for matching
func normalizeQuestion(q string) string {
	q = strings.ToLower(strings.TrimSpace(q))

	// Remove punctuation
	q = regexp.MustCompile(`[^\w\s]`).ReplaceAllString(q, "")

	// Normalize whitespace
	q = regexp.MustCompile(`\s+`).ReplaceAllString(q, " ")

	// Normalize common variations
	replacements := map[string]string{
		"dl 345":  "dl345",
		"dl 380":  "dl380",
		"gen 12":  "gen12",
		"gen12":   "gen12",
		"ilo 7":   "ilo7",
		"ilo 6":   "ilo6",
		"ddr 5":   "ddr5",
		"ddr 4":   "ddr4",
		"pcie5":   "pcie gen5",
		"pcie 5":  "pcie gen5",
		"part #":  "sku",
		"part no": "sku",
		"p/n":     "sku",
	}

	for old, new := range replacements {
		q = strings.ReplaceAll(q, old, new)
	}

	return q
}

// extractKeyTerms extracts important terms for fuzzy matching
func extractKeyTerms(normalized string) []string {
	// Remove common stop words
	stopWords := map[string]bool{
		"what": true, "is": true, "the": true, "a": true, "an": true,
		"does": true, "do": true, "can": true, "how": true, "many": true,
		"for": true, "in": true, "on": true, "of": true, "to": true,
		"with": true, "and": true, "or": true, "please": true, "me": true,
		"tell": true, "give": true, "show": true, "i": true, "need": true,
	}

	words := strings.Fields(normalized)
	var terms []string

	for _, w := range words {
		if len(w) >= 3 && !stopWords[w] {
			terms = append(terms, w)
		}
	}

	return terms
}

// Stats returns statistics about the knowledge base
func (kb *KnowledgeBase) Stats() map[string]int {
	stats := make(map[string]int)

	var count int
	if kb.db.QueryRow("SELECT COUNT(*) FROM model_facts").Scan(&count) == nil {
		stats["model_facts"] = count
	}
	if kb.db.QueryRow("SELECT COUNT(*) FROM known_processors").Scan(&count) == nil {
		stats["known_processors"] = count
	}
	if kb.db.QueryRow("SELECT COUNT(*) FROM canonical_questions").Scan(&count) == nil {
		stats["canonical_questions"] = count
	}
	if kb.db.QueryRow("SELECT COUNT(*) FROM mismatch_rules").Scan(&count) == nil {
		stats["mismatch_rules"] = count
	}
	if kb.db.QueryRow("SELECT COUNT(*) FROM learned_interactions").Scan(&count) == nil {
		stats["learned_interactions"] = count
	}

	return stats
}

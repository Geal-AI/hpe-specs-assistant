package knowledge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Store provides runtime access to knowledge packs and learning data
type Store struct {
	mu sync.RWMutex

	// Loaded knowledge packs
	packs []*KnowledgePack

	// Combined indexes for fast lookup
	modelFacts    map[string]*ModelFacts
	mismatchRules []*compiledMismatchRule
	canonicalQA   map[string]*CanonicalAnswer
	components    map[string]*Component

	// Learning data (if writable)
	learningPack *LearningPack
	learningPath string
	dataKey      []byte

	// Limits from license
	maxEntries int
}

// compiledMismatchRule has pre-compiled regex
type compiledMismatchRule struct {
	*MismatchRule
	pattern *regexp.Regexp
}

// StoreConfig configures the knowledge store
type StoreConfig struct {
	KnowledgePaths []string // Paths to .gealkb files
	LearningPath   string   // Path to .gealai file (created if doesn't exist)
	DataKey        []byte   // Encryption key from license
	MaxEntries     int      // Maximum Q&A entries allowed
}

// NewStore creates a new knowledge store
func NewStore(cfg StoreConfig) (*Store, error) {
	s := &Store{
		modelFacts:  make(map[string]*ModelFacts),
		canonicalQA: make(map[string]*CanonicalAnswer),
		components:  make(map[string]*Component),
		dataKey:     cfg.DataKey,
		maxEntries:  cfg.MaxEntries,
	}

	// Add built-in mismatch rules (these are authoritative and always loaded)
	s.addBuiltInMismatchRules()

	// Load all knowledge packs
	for _, path := range cfg.KnowledgePaths {
		if err := s.loadKnowledgePack(path); err != nil {
			return nil, fmt.Errorf("loading %s: %w", path, err)
		}
	}

	// Load or create learning pack
	if cfg.LearningPath != "" {
		s.learningPath = cfg.LearningPath
		if err := s.loadOrCreateLearningPack(); err != nil {
			return nil, fmt.Errorf("loading learning pack: %w", err)
		}
	}

	return s, nil
}

// addBuiltInMismatchRules adds hardcoded mismatch rules for critical corrections
func (s *Store) addBuiltInMismatchRules() {
	builtInRules := []*MismatchRule{
		// Processor mixing rules
		{
			ID:             1001,
			RuleName:       "no-processor-mixing",
			Description:    "Mixing different processor types is not allowed",
			TriggerPattern: `(mix|combine|e-core.*p-core|p-core.*e-core|sierra.*granite|granite.*sierra|6\d{3}e.*6\d{3}p|6\d{3}p.*6\d{3}e).*(processor|cpu|socket|dual)|(dual|two|2).*(socket|processor).*(mix|e-core|p-core|different)`,
			AppliesToModel: "",
			CorrectionType: "configuration_not_supported",
			CorrectionMessage: `**No, mixing E-Core and P-Core processors is NOT allowed.**

Per the DL380 Gen12 QuickSpecs (Rule ID 23): "Mixing of Processors is not allowed."

This means in a dual-socket configuration:
- Both processors must be the **same model** (e.g., two 6780E or two 6730P)
- You **cannot** mix E-Core (Sierra Forest, 6xxxE) with P-Core (Granite Rapids, 6xxxP)
- You **cannot** mix different SKUs even within the same core type

**Valid configurations:**
- 2x Intel Xeon 6780E (E-Core, Sierra Forest)
- 2x Intel Xeon 6730P (P-Core, Granite Rapids)

**Invalid configurations:**
- 1x 6780E + 1x 6730P (mixing E-Core and P-Core)
- 1x 6780E + 1x 6766E (mixing different E-Core models)`,
			Priority: 100,
		},
		// DDR4 on Gen12
		{
			ID:                1002,
			RuleName:          "no-ddr4-gen12",
			Description:       "DDR4 is not supported on Gen12 servers",
			TriggerPattern:    `ddr4.*(dl380|dl345|gen12|gen 12)|gen12.*ddr4|(dl380|dl345).*ddr4`,
			AppliesToModel:    "",
			CorrectionType:    "technology_mismatch",
			CorrectionMessage: "**No, DDR4 memory is NOT supported on Gen12 servers.**\n\nHPE ProLiant Gen12 servers (DL380, DL345, etc.) exclusively use **DDR5** memory. DDR4 is not compatible.\n\nIf you have existing DDR4 memory, it cannot be used in Gen12 servers.",
			Priority:          100,
		},
		// iLO 6 on Gen12
		{
			ID:                1003,
			RuleName:          "no-ilo6-gen12",
			Description:       "iLO 6 is not used on Gen12 servers",
			TriggerPattern:    `ilo\s*6.*(dl380|dl345|gen12)|gen12.*ilo\s*6|(dl380|dl345).*ilo\s*6`,
			AppliesToModel:    "",
			CorrectionType:    "technology_mismatch",
			CorrectionMessage: "**Gen12 servers use iLO 7, not iLO 6.**\n\nHPE ProLiant Gen12 servers include **iLO 7** (Integrated Lights-Out 7) as the management controller. iLO 6 was used in Gen11 servers.",
			Priority:          100,
		},
	}

	for _, rule := range builtInRules {
		re, err := regexp.Compile("(?i)" + rule.TriggerPattern)
		if err != nil {
			continue // Skip invalid patterns
		}
		s.mismatchRules = append(s.mismatchRules, &compiledMismatchRule{
			MismatchRule: rule,
			pattern:      re,
		})
	}
}

// loadKnowledgePack loads a single .gealkb file and merges into indexes
func (s *Store) loadKnowledgePack(path string) error {
	pack, err := LoadKnowledgePack(path, s.dataKey)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.packs = append(s.packs, pack)

	// Merge model facts
	for k, v := range pack.ModelFacts {
		s.modelFacts[k] = v
		// Also index by short name
		shortName := strings.Split(k, " ")[0]
		s.modelFacts[shortName] = v
	}

	// Compile and add mismatch rules
	for _, rule := range pack.MismatchRules {
		re, err := regexp.Compile("(?i)" + rule.TriggerPattern)
		if err != nil {
			continue // Skip invalid patterns
		}
		s.mismatchRules = append(s.mismatchRules, &compiledMismatchRule{
			MismatchRule: rule,
			pattern:      re,
		})
	}

	// Merge canonical Q&A
	for k, v := range pack.CanonicalQA {
		s.canonicalQA[k] = v
	}

	// Merge components
	for k, v := range pack.Components {
		s.components[k] = v
	}

	return nil
}

// loadOrCreateLearningPack loads existing or creates new learning pack
func (s *Store) loadOrCreateLearningPack() error {
	if _, err := os.Stat(s.learningPath); os.IsNotExist(err) {
		// Create new learning pack
		s.learningPack = NewLearningPack()
		return s.saveLearningPack()
	}

	// Load existing
	lp, err := LoadLearningPack(s.learningPath, s.dataKey)
	if err != nil {
		return err
	}
	s.learningPack = lp

	// Merge learned Q&A into canonical index
	s.mu.Lock()
	for k, v := range lp.LearnedQA {
		if v.Confidence >= 0.7 {
			s.canonicalQA[k] = &CanonicalAnswer{
				QuestionNorm: v.QuestionNorm,
				Answer:       v.Answer,
				Confidence:   v.Confidence,
				Source:       "learned",
			}
		}
	}
	s.mu.Unlock()

	return nil
}

// saveLearningPack saves the learning pack to disk
func (s *Store) saveLearningPack() error {
	if s.learningPack == nil || s.learningPath == "" {
		return nil
	}
	return s.learningPack.Save(s.learningPath, s.dataKey)
}

// QueryResult represents the result of a knowledge lookup
type QueryResult struct {
	Found            bool
	Source           string // "canonical", "mismatch", "model_facts", "learned"
	Answer           string
	Confidence       float64
	MismatchDetected bool
	MismatchType     string
	RequiresLLM      bool
}

// Query performs a comprehensive knowledge lookup
func (s *Store) Query(ctx context.Context, query string, detectedModel string) *QueryResult {
	result := &QueryResult{RequiresLLM: true}

	s.mu.RLock()
	defer s.mu.RUnlock()

	// Step 1: Check for mismatches first
	if rule := s.checkMismatch(query, detectedModel); rule != nil {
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
	normalized := normalizeQuestion(query)
	if ca, ok := s.canonicalQA[normalized]; ok && ca.Confidence >= 0.7 {
		result.Found = true
		result.Source = ca.Source
		if result.Source == "" {
			result.Source = "canonical"
		}
		result.Answer = ca.Answer
		result.Confidence = ca.Confidence
		result.RequiresLLM = false
		return result
	}

	// Step 3: Try fuzzy match
	if ca := s.fuzzyLookup(normalized, detectedModel); ca != nil {
		result.Found = true
		result.Source = "canonical"
		result.Answer = ca.Answer
		result.Confidence = ca.Confidence * 0.8 // Reduce confidence for fuzzy
		result.RequiresLLM = false
		return result
	}

	// Step 4: Check if we can answer from model facts
	if facts := s.getModelFacts(detectedModel); facts != nil {
		if answer := answerFromFacts(query, facts); answer != "" {
			result.Found = true
			result.Source = "model_facts"
			result.Answer = answer
			result.Confidence = 1.0
			result.RequiresLLM = false
			return result
		}
	}

	// Step 5: Requires LLM
	return result
}

// checkMismatch checks if the query contains any mismatched assumptions
func (s *Store) checkMismatch(query string, detectedModel string) *MismatchRule {
	queryLower := strings.ToLower(query)

	for _, rule := range s.mismatchRules {
		// Check if rule applies to this model
		if rule.AppliesToModel != "" && rule.AppliesToModel != detectedModel {
			continue
		}

		if rule.pattern.MatchString(queryLower) {
			return rule.MismatchRule
		}
	}

	return nil
}

// fuzzyLookup tries to find similar questions
func (s *Store) fuzzyLookup(normalized string, model string) *CanonicalAnswer {
	terms := extractKeyTerms(normalized)
	if len(terms) == 0 {
		return nil
	}

	var bestMatch *CanonicalAnswer
	bestScore := 0

	for _, ca := range s.canonicalQA {
		// Check model scope
		if ca.ModelScope != "" && ca.ModelScope != model {
			continue
		}

		// Count matching terms
		score := 0
		for _, term := range terms {
			if strings.Contains(ca.QuestionNorm, term) {
				score++
			}
		}

		if score > bestScore && score >= len(terms)/2 {
			bestScore = score
			bestMatch = ca
		}
	}

	return bestMatch
}

// getModelFacts returns facts about a server model
func (s *Store) getModelFacts(model string) *ModelFacts {
	if mf, ok := s.modelFacts[model]; ok {
		return mf
	}

	// Try uppercase
	if mf, ok := s.modelFacts[strings.ToUpper(model)]; ok {
		return mf
	}

	// Try extracting model name
	model = strings.ToUpper(model)
	for key, mf := range s.modelFacts {
		if strings.Contains(model, strings.ToUpper(strings.Split(key, " ")[0])) {
			return mf
		}
	}

	return nil
}

// GetComponent returns a component by SKU
func (s *Store) GetComponent(sku string) *Component {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.components[sku]
}

// RecordInteraction records an interaction for learning
func (s *Store) RecordInteraction(question, answer, source string, responseMS int) {
	if s.learningPack == nil {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Add to interactions
	s.learningPack.Interactions = append(s.learningPack.Interactions, &Interaction{
		Timestamp:  time.Now().UTC(),
		Question:   question,
		Answer:     answer,
		Source:     source,
		ResponseMS: responseMS,
	})

	// Update statistics
	s.learningPack.Statistics.TotalQueries++
	s.learningPack.Statistics.LastQuery = time.Now().UTC()

	switch source {
	case "canonical":
		s.learningPack.Statistics.CanonicalHits++
	case "learned":
		s.learningPack.Statistics.LearnedHits++
	case "llm":
		s.learningPack.Statistics.LLMQueries++

		// Consider promoting LLM answer to learned
		normalized := normalizeQuestion(question)
		if existing, ok := s.learningPack.LearnedQA[normalized]; ok {
			existing.HitCount++
			existing.LastSeen = time.Now().UTC()
		} else {
			s.learningPack.LearnedQA[normalized] = &LearnedAnswer{
				Question:     question,
				QuestionNorm: normalized,
				Answer:       answer,
				HitCount:     1,
				FirstSeen:    time.Now().UTC(),
				LastSeen:     time.Now().UTC(),
				Confidence:   0.5, // Start with low confidence
			}
		}
	}

	// Periodically save (every 10 queries)
	if s.learningPack.Statistics.TotalQueries%10 == 0 {
		go s.saveLearningPack()
	}
}

// Stats returns statistics about the store
func (s *Store) Stats() map[string]int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	stats := map[string]int{
		"packs":          len(s.packs),
		"model_facts":    len(s.modelFacts),
		"mismatch_rules": len(s.mismatchRules),
		"canonical_qa":   len(s.canonicalQA),
		"components":     len(s.components),
	}

	if s.learningPack != nil {
		stats["learned_qa"] = len(s.learningPack.LearnedQA)
		stats["interactions"] = len(s.learningPack.Interactions)
	}

	return stats
}

// Close saves any pending data
func (s *Store) Close() error {
	return s.saveLearningPack()
}

// Helper functions

func normalizeQuestion(q string) string {
	q = strings.ToLower(strings.TrimSpace(q))
	q = regexp.MustCompile(`[^\w\s]`).ReplaceAllString(q, "")
	q = regexp.MustCompile(`\s+`).ReplaceAllString(q, " ")

	replacements := map[string]string{
		"dl 345": "dl345", "dl 380": "dl380",
		"gen 12": "gen12", "ilo 7": "ilo7", "ilo 6": "ilo6",
		"ddr 5": "ddr5", "ddr 4": "ddr4",
		"pcie5": "pcie gen5", "pcie 5": "pcie gen5",
		"part #": "sku", "part no": "sku", "p/n": "sku",
	}

	for old, new := range replacements {
		q = strings.ReplaceAll(q, old, new)
	}

	return q
}

func extractKeyTerms(normalized string) []string {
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

func answerFromFacts(query string, facts *ModelFacts) string {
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
			return fmt.Sprintf("The %s uses **%s** memory.", facts.ModelName, facts.MemoryType)
		}
		if strings.Contains(queryLower, "ddr4") {
			return fmt.Sprintf("**No**, the %s only supports **DDR5** memory. DDR4 is not compatible with Gen12 servers.",
				facts.ModelName)
		}
	}

	// iLO questions
	if strings.Contains(queryLower, "ilo") || strings.Contains(queryLower, "management") {
		if strings.Contains(queryLower, "ilo6") || strings.Contains(queryLower, "ilo 6") {
			return fmt.Sprintf("The %s does **not** use iLO6. Gen12 servers use **%s**.",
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

// LoadFromDirectory loads all .gealkb files from a directory
func LoadFromDirectory(dir string, dataKey []byte, learningPath string, maxEntries int) (*Store, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.gealkb"))
	if err != nil {
		return nil, err
	}

	if len(matches) == 0 {
		return nil, fmt.Errorf("no .gealkb files found in %s", dir)
	}

	return NewStore(StoreConfig{
		KnowledgePaths: matches,
		LearningPath:   learningPath,
		DataKey:        dataKey,
		MaxEntries:     maxEntries,
	})
}

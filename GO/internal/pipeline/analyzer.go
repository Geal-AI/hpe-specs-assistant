package pipeline

import (
	"regexp"
	"strings"

	"hpe-specs/pkg/models"
)

var (
	// Model patterns - match with or without Gen12 suffix
	// Also match shorthand like "380" or "345" when used in context
	modelPatterns = []string{
		`DL380(?:\s*(?:Gen\s*)?12)?`,
		`DL345(?:\s*(?:Gen\s*)?12)?`,
		`DL360(?:\s*(?:Gen\s*)?12)?`,
		`DL385(?:\s*(?:Gen\s*)?12)?`,
		`ML350(?:\s*(?:Gen\s*)?12)?`,
	}

	// Shorthand patterns - match "380", "345" etc. as standalone numbers
	// These are only used when a full model is already detected (context)
	shorthandPatterns = map[string]string{
		"380": "DL380",
		"345": "DL345",
		"360": "DL360",
		"385": "DL385",
		"350": "ML350",
	}

	// SKU patterns
	skuPattern    = regexp.MustCompile(`\b[A-Z]?\d{5,6}-B21\b`)
	skuPatternAlt = regexp.MustCompile(`\b[A-Z]\d{4,5}[A-Z]?\b`)

	// Entity patterns
	capacityPattern = regexp.MustCompile(`\b(\d+(?:\.\d+)?)\s*(GB|TB|MB)\b`)
	speedPattern    = regexp.MustCompile(`\b(\d+)\s*(MT/s|GHz|MHz|Gb|GbE|GT/s)\b`)
	coresPattern    = regexp.MustCompile(`\b(\d+)\s*(?:cores?|C)\b`)
	wattagePattern  = regexp.MustCompile(`\b(\d+)\s*(?:W|watts?|TDP)\b`)

	// Intent patterns
	intentPatterns = map[models.Intent][]string{
		models.IntentCompare: {
			"compare", "difference", "vs", "versus", "between",
			"better", "which one", "differ",
		},
		models.IntentConfigure: {
			"can i use", "compatible", "work with", "together",
			"supported", "allowed", "mix", "combine", "require",
		},
		models.IntentRecommend: {
			"recommend", "best", "should i", "suggest", "ideal",
			"which", "what should",
		},
		models.IntentList: {
			"list", "what are", "show me all", "available", "options",
			"what.*options", "all.*supported",
		},
		models.IntentExplain: {
			"what is", "explain", "how does", "why", "definition",
			"mean", "what does",
		},
	}

	// Category keywords (for query classification)
	// Note: Include both singular and plural forms to ensure matching
	categoryKeywords = map[models.Category][]string{
		models.CategoryProcessor: {
			"processor", "processors", "cpu", "cpus", "xeon", "epyc",
			"cores", "core", "ghz", "heat sink", "heatsink", "tdp",
			"granite rapids", "sierra forest", "turin",
		},
		models.CategoryMemory: {
			"memory", "dimm", "dimms", "ddr5", "ddr4", "ram",
			"mt/s", "channel", "channels", "rdimm", "capacity",
		},
		models.CategoryStorage: {
			"storage", "drive", "drives", "hdd", "hdds", "ssd", "ssds",
			"nvme", "sas", "sata", "edsff", "raid", "controller",
			"backplane", "cage",
		},
		models.CategoryNetworking: {
			"network", "networking", "ethernet", "ocp", "nic", "nics",
			"adapter", "adapters", "gbe", "sfp", "qsfp", "infiniband",
			"fibre channel", "hba",
		},
		models.CategoryGPU: {
			"gpu", "gpus", "graphics", "nvidia", "accelerator", "accelerators",
			"l40", "l4", "h100", "double-wide", "single-wide",
		},
		models.CategoryPower: {
			"power", "psu", "psus", "power supply", "power supplies",
			"platinum", "titanium", "flex slot",
		},
		models.CategoryCooling: {
			"fan", "fans", "cooling", "thermal", "dlc", "liquid cooling",
			"ambient", "temperature",
		},
		models.CategoryConfiguration: {
			"configure", "configuration", "cto", "rules", "smart chassis", "fio",
		},
		models.CategoryChassis: {
			"chassis", "form factor", "lff", "sff", "dimension", "dimensions",
			"front bay", "rear bay",
		},
		models.CategoryRiser: {
			"riser", "risers", "pcie", "pcie slot", "pcie slots", "expansion",
		},
		models.CategoryBoot: {
			"boot", "boot device", "ns204i", "m.2",
		},
	}
)

// Analyzer handles query analysis
type Analyzer struct {
	modelRegexes []*regexp.Regexp
}

// NewAnalyzer creates a new query analyzer
func NewAnalyzer() *Analyzer {
	a := &Analyzer{
		modelRegexes: make([]*regexp.Regexp, len(modelPatterns)),
	}

	for i, pattern := range modelPatterns {
		a.modelRegexes[i] = regexp.MustCompile(`(?i)` + pattern)
	}

	return a
}

// Analyze analyzes a query and extracts structured information
func (a *Analyzer) Analyze(query string) *models.QueryAnalysis {
	analysis := &models.QueryAnalysis{
		OriginalQuery: query,
		TargetModels:  a.extractModels(query),
		Categories:    a.extractCategories(query),
		Intent:        a.detectIntent(query),
		Entities:      a.extractEntities(query),
		Confidence:    0.8, // Default confidence
	}

	// Detect if user wants to list/see SKUs
	analysis.WantsSKUList = a.detectSKUListIntent(query)

	// Determine if LLM is needed
	analysis.RequiresLLM = a.needsLLM(analysis)

	// Check if clarification is needed
	// Don't ask for clarification if user wants SKU list - we can show available categories
	if len(analysis.TargetModels) == 0 && len(analysis.Categories) == 0 && !analysis.WantsSKUList {
		analysis.Clarification = "Which HPE ProLiant server model are you asking about?"
		analysis.Confidence = 0.3
	}

	return analysis
}

// extractModels finds server model references in the query
func (a *Analyzer) extractModels(query string) []string {
	models := make(map[string]bool)

	// First pass: find full model names (DL380, DL345, etc.)
	for _, re := range a.modelRegexes {
		matches := re.FindAllString(query, -1)
		for _, m := range matches {
			// Normalize the model name
			normalized := normalizeModelName(m)
			models[normalized] = true
		}
	}

	// Second pass: if we found at least one model, look for shorthand references
	// This handles "dl380 and 345" where "345" should be interpreted as DL345
	if len(models) > 0 {
		queryLower := strings.ToLower(query)
		for shorthand, fullModel := range shorthandPatterns {
			// Check if shorthand appears as a standalone number (with word boundaries)
			pattern := regexp.MustCompile(`\b` + shorthand + `\b`)
			if pattern.MatchString(queryLower) {
				// Make sure we didn't already capture this as part of a full model
				alreadyCaptured := false
				for model := range models {
					if strings.Contains(strings.ToUpper(model), shorthand) {
						alreadyCaptured = true
						break
					}
				}
				if !alreadyCaptured {
					models[fullModel] = true
				}
			}
		}
	}

	result := make([]string, 0, len(models))
	for model := range models {
		result = append(result, model)
	}
	return result
}

// normalizeModelName normalizes a model name to a standard format
func normalizeModelName(model string) string {
	model = strings.ToUpper(model)
	model = regexp.MustCompile(`\s+`).ReplaceAllString(model, " ")

	// Ensure "Gen" format
	model = regexp.MustCompile(`GEN\s*(\d+)`).ReplaceAllString(model, "Gen$1")

	// Add space between model and Gen if missing
	model = regexp.MustCompile(`(DL\d{3})(Gen)`).ReplaceAllString(model, "$1 $2")

	return model
}

// extractCategories identifies relevant categories from the query
func (a *Analyzer) extractCategories(query string) []models.Category {
	queryLower := strings.ToLower(query)
	categories := make(map[models.Category]int)

	for cat, keywords := range categoryKeywords {
		score := 0
		for _, kw := range keywords {
			// Use word boundary matching to avoid false positives like "supported" matching "port"
			if matchesWholeWord(queryLower, kw) {
				score++
			}
		}
		if score > 0 {
			categories[cat] = score
		}
	}

	// Sort by score and return top categories
	result := make([]models.Category, 0, len(categories))
	for cat := range categories {
		result = append(result, cat)
	}

	return result
}

// matchesWholeWord checks if a keyword matches as a whole word in the query
func matchesWholeWord(query, keyword string) bool {
	// For multi-word keywords, use simple contains
	if strings.Contains(keyword, " ") {
		return strings.Contains(query, keyword)
	}

	// For single words, check word boundaries
	idx := strings.Index(query, keyword)
	if idx == -1 {
		return false
	}

	// Check character before the match (if any)
	if idx > 0 {
		prevChar := query[idx-1]
		if isWordChar(prevChar) {
			return false
		}
	}

	// Check character after the match (if any)
	endIdx := idx + len(keyword)
	if endIdx < len(query) {
		nextChar := query[endIdx]
		if isWordChar(nextChar) {
			return false
		}
	}

	return true
}

// isWordChar returns true if the character is part of a word
func isWordChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// detectIntent determines the query intent
func (a *Analyzer) detectIntent(query string) models.Intent {
	queryLower := strings.ToLower(query)

	// Score each intent
	maxScore := 0
	bestIntent := models.IntentLookup // default

	for intent, patterns := range intentPatterns {
		score := 0
		for _, pattern := range patterns {
			if strings.Contains(queryLower, pattern) {
				score++
			}
		}
		if score > maxScore {
			maxScore = score
			bestIntent = intent
		}
	}

	return bestIntent
}

// extractEntities extracts structured entities from the query
func (a *Analyzer) extractEntities(query string) []models.Entity {
	var entities []models.Entity

	// Extract SKUs
	skus := skuPattern.FindAllString(query, -1)
	for _, sku := range skus {
		entities = append(entities, models.Entity{
			Type:  models.EntitySKU,
			Value: sku,
		})
	}

	// Extract capacities
	capacities := capacityPattern.FindAllStringSubmatch(query, -1)
	for _, match := range capacities {
		if len(match) >= 3 {
			entities = append(entities, models.Entity{
				Type:  models.EntityCapacity,
				Value: match[1],
				Unit:  match[2],
			})
		}
	}

	// Extract speeds
	speeds := speedPattern.FindAllStringSubmatch(query, -1)
	for _, match := range speeds {
		if len(match) >= 3 {
			entities = append(entities, models.Entity{
				Type:  models.EntitySpeed,
				Value: match[1],
				Unit:  match[2],
			})
		}
	}

	// Extract core counts
	cores := coresPattern.FindAllStringSubmatch(query, -1)
	for _, match := range cores {
		if len(match) >= 2 {
			entities = append(entities, models.Entity{
				Type:  models.EntityCores,
				Value: match[1],
			})
		}
	}

	// Extract wattage
	watts := wattagePattern.FindAllStringSubmatch(query, -1)
	for _, match := range watts {
		if len(match) >= 2 {
			entities = append(entities, models.Entity{
				Type:  models.EntityWattage,
				Value: match[1],
				Unit:  "W",
			})
		}
	}

	return entities
}

// detectSKUListIntent checks if the user wants to list/see SKUs
func (a *Analyzer) detectSKUListIntent(query string) bool {
	queryLower := strings.ToLower(query)

	// Check for SKU-related keywords
	hasSKU := strings.Contains(queryLower, "sku") ||
		strings.Contains(queryLower, "part number") ||
		strings.Contains(queryLower, "part numbers")

	// Check for listing intent
	hasListIntent := strings.Contains(queryLower, "list") ||
		strings.Contains(queryLower, "show") ||
		strings.Contains(queryLower, "give me") ||
		strings.Contains(queryLower, "what are") ||
		strings.Contains(queryLower, "all the") ||
		strings.Contains(queryLower, "available")

	return hasSKU && hasListIntent
}

// needsLLM determines if an LLM is needed to answer the query
func (a *Analyzer) needsLLM(analysis *models.QueryAnalysis) bool {
	// Simple lookups with specific SKUs don't need LLM - we can return the row directly
	for _, entity := range analysis.Entities {
		if entity.Type == models.EntitySKU {
			return false
		}
	}

	// Pure list intents for a single category may not need LLM
	// But most other queries benefit from LLM synthesis to provide a proper answer
	if analysis.Intent == models.IntentList && len(analysis.Categories) == 1 {
		return false
	}

	// Default: use LLM for better answers
	// The LLM synthesizes information from retrieved sections into a coherent response
	return true
}

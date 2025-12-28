package pipeline

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"hpe-specs/internal/docs"
	"hpe-specs/pkg/models"
)

// ScoredSection represents a section with a relevance score
type ScoredSection struct {
	Section *models.Section
	Score   float64
	Reason  string
}

// Retriever handles retrieval of relevant sections
type Retriever struct {
	index *docs.Index
}

// NewRetriever creates a new retriever
func NewRetriever(index *docs.Index) *Retriever {
	return &Retriever{index: index}
}

// Retrieve retrieves relevant sections based on query analysis
func (r *Retriever) Retrieve(analysis *models.QueryAnalysis, maxSections int) []*ScoredSection {
	var scored []*ScoredSection
	seen := make(map[string]bool)

	// Strategy 0: SKU list retrieval - get sections with tables containing SKUs
	// This is triggered when user asks "list skus", "show me all skus", etc.
	if analysis.WantsSKUList {
		scored = r.retrieveSKUSections(analysis, maxSections, seen)
		if len(scored) >= maxSections {
			return scored[:maxSections]
		}
	}

	// Strategy 1: SKU-based retrieval (highest priority)
	for _, entity := range analysis.Entities {
		if entity.Type == models.EntitySKU {
			sections := r.index.GetSectionsBySKU(entity.Value)
			for _, section := range sections {
				if !seen[section.ID] {
					seen[section.ID] = true
					scored = append(scored, &ScoredSection{
						Section: section,
						Score:   1.0, // Highest score for direct SKU match
						Reason:  "SKU match: " + entity.Value,
					})
				}
			}
		}
	}

	// Strategy 2: Model + Category retrieval
	for _, model := range analysis.TargetModels {
		for _, cat := range analysis.Categories {
			sections := r.index.GetSectionsByCategoryForModel(cat, model)
			for _, section := range sections {
				if !seen[section.ID] {
					seen[section.ID] = true
					scored = append(scored, &ScoredSection{
						Section: section,
						Score:   0.8,
						Reason:  "Category match: " + string(cat) + " for " + model,
					})
				}
			}
		}
	}

	// Strategy 3: Category-only retrieval (if no models specified)
	if len(analysis.TargetModels) == 0 {
		for _, cat := range analysis.Categories {
			sections := r.index.GetSectionsByCategory(cat)
			for _, section := range sections {
				if !seen[section.ID] {
					seen[section.ID] = true
					scored = append(scored, &ScoredSection{
						Section: section,
						Score:   0.6,
						Reason:  "Category match: " + string(cat),
					})
				}
			}
		}
	}

	// Strategy 4: Keyword search (fallback)
	if len(scored) < maxSections/2 {
		keywords := extractKeywords(analysis.OriginalQuery)
		for _, kw := range keywords {
			sections := r.index.SearchSections(kw)
			for _, section := range sections {
				if !seen[section.ID] {
					seen[section.ID] = true
					scored = append(scored, &ScoredSection{
						Section: section,
						Score:   0.4,
						Reason:  "Keyword match: " + kw,
					})
				}
			}
		}
	}

	// Boost scores based on additional signals
	for _, s := range scored {
		headingLower := strings.ToLower(s.Section.Heading)
		queryLower := strings.ToLower(analysis.OriginalQuery)

		// Strong boost if heading directly relates to query categories
		for _, cat := range analysis.Categories {
			catStr := string(cat)
			if strings.Contains(headingLower, catStr) {
				s.Score += 0.3
			}
			// Also check for related terms
			switch cat {
			case models.CategoryProcessor:
				if strings.Contains(headingLower, "processor") ||
					strings.Contains(headingLower, "xeon") ||
					strings.Contains(headingLower, "epyc") ||
					strings.Contains(headingLower, "cpu") {
					s.Score += 0.25
				}
			case models.CategoryMemory:
				if strings.Contains(headingLower, "memory") ||
					strings.Contains(headingLower, "dimm") ||
					strings.Contains(headingLower, "ddr") {
					s.Score += 0.25
				}
			case models.CategoryStorage:
				if strings.Contains(headingLower, "storage") ||
					strings.Contains(headingLower, "drive") ||
					strings.Contains(headingLower, "raid") ||
					strings.Contains(headingLower, "controller") {
					s.Score += 0.25
				}
			case models.CategoryNetworking:
				if strings.Contains(headingLower, "network") ||
					strings.Contains(headingLower, "ethernet") ||
					strings.Contains(headingLower, "ocp") ||
					strings.Contains(headingLower, "nic") {
					s.Score += 0.25
				}
			case models.CategoryGPU:
				if strings.Contains(headingLower, "gpu") ||
					strings.Contains(headingLower, "graphic") ||
					strings.Contains(headingLower, "nvidia") {
					s.Score += 0.25
				}
			case models.CategoryPower:
				if strings.Contains(headingLower, "power") ||
					strings.Contains(headingLower, "psu") {
					s.Score += 0.25
				}
			}
		}

		// Boost if section heading matches query terms
		for _, word := range strings.Fields(queryLower) {
			if len(word) > 3 && strings.Contains(headingLower, word) {
				s.Score += 0.1
			}
		}

		// Boost sections with tables (often contain key data)
		if len(s.Section.Tables) > 0 {
			s.Score += 0.15
		}

		// Penalty for sections whose headings clearly don't match the query
		if len(analysis.Categories) > 0 {
			matchesAny := false
			for _, cat := range analysis.Categories {
				if sectionMatchesCategory(headingLower, cat) {
					matchesAny = true
					break
				}
			}
			if !matchesAny {
				// Penalize sections that don't have category-related headings
				s.Score -= 0.2
			}
		}

		// Slight penalty for very deep sections
		if s.Section.Level > 4 {
			s.Score -= 0.1
		}
	}

	// Sort by score descending
	sort.Slice(scored, func(i, j int) bool {
		return scored[i].Score > scored[j].Score
	})

	// Limit results
	if len(scored) > maxSections {
		scored = scored[:maxSections]
	}

	return scored
}

// RetrieveForSKU retrieves all information about a specific SKU
func (r *Retriever) RetrieveForSKU(sku string) []*ScoredSection {
	sections := r.index.GetSectionsBySKU(sku)
	var scored []*ScoredSection

	for _, section := range sections {
		scored = append(scored, &ScoredSection{
			Section: section,
			Score:   1.0,
			Reason:  "Direct SKU lookup",
		})

		// Also include parent section for context
		if section.Parent != nil {
			scored = append(scored, &ScoredSection{
				Section: section.Parent,
				Score:   0.5,
				Reason:  "Parent context",
			})
		}
	}

	return scored
}

// sectionMatchesCategory checks if a section heading relates to a category
func sectionMatchesCategory(headingLower string, cat models.Category) bool {
	categoryHeadingKeywords := map[models.Category][]string{
		models.CategoryProcessor:     {"processor", "xeon", "epyc", "cpu", "core"},
		models.CategoryMemory:        {"memory", "dimm", "ddr", "ram"},
		models.CategoryStorage:       {"storage", "drive", "raid", "controller", "backplane", "cage", "nvme", "ssd", "hdd"},
		models.CategoryNetworking:    {"network", "ethernet", "ocp", "nic", "adapter", "hba", "fibre"},
		models.CategoryGPU:           {"gpu", "graphic", "nvidia", "accelerator"},
		models.CategoryPower:         {"power", "psu", "supply", "watt"},
		models.CategoryCooling:       {"fan", "cool", "thermal"},
		models.CategoryConfiguration: {"config", "rule", "cto"},
		models.CategoryChassis:       {"chassis", "form factor", "lff", "sff"},
		models.CategoryRiser:         {"riser", "pcie", "slot", "expansion"},
		models.CategoryBoot:          {"boot", "m.2", "ns204"},
	}

	if keywords, ok := categoryHeadingKeywords[cat]; ok {
		for _, kw := range keywords {
			if strings.Contains(headingLower, kw) {
				return true
			}
		}
	}
	return false
}

// retrieveSKUSections retrieves sections that contain tables with SKUs
// This is used when user wants to list SKUs without specifying a category
func (r *Retriever) retrieveSKUSections(analysis *models.QueryAnalysis, maxSections int, seen map[string]bool) []*ScoredSection {
	var scored []*ScoredSection

	// SKU pattern to identify tables with SKUs
	skuPattern := regexp.MustCompile(`\b[A-Z]?\d{5,6}-B21\b`)

	// Priority categories for SKU listings (these categories typically have SKU tables)
	priorityCategories := []models.Category{
		models.CategoryProcessor,
		models.CategoryMemory,
		models.CategoryStorage,
		models.CategoryNetworking,
		models.CategoryGPU,
		models.CategoryPower,
		models.CategoryRiser,
	}

	// If user specified categories, use those instead
	if len(analysis.Categories) > 0 {
		priorityCategories = analysis.Categories
	}

	// Iterate through all documents and their sections
	for _, doc := range r.index.Documents {
		for _, section := range doc.AllSections {
			if seen[section.ID] {
				continue
			}

			// Skip sections without tables
			if len(section.Tables) == 0 {
				continue
			}

			// Count SKUs in tables
			skuCount := 0
			for _, table := range section.Tables {
				for _, row := range table.Rows {
					for _, cell := range row {
						if skuPattern.MatchString(cell) {
							skuCount++
						}
					}
				}
			}

			// Skip sections with no SKUs
			if skuCount == 0 {
				continue
			}

			// Calculate score based on SKU count and category priority
			score := 0.5 + float64(skuCount)*0.02 // Base score + bonus per SKU
			if score > 0.95 {
				score = 0.95 // Cap at 0.95
			}

			// Boost for priority categories
			headingLower := strings.ToLower(section.Heading)
			for _, cat := range priorityCategories {
				if sectionMatchesCategory(headingLower, cat) {
					score += 0.15
					break
				}
			}

			// Filter by model if specified
			if len(analysis.TargetModels) > 0 {
				modelMatch := false
				docModelLower := strings.ToLower(doc.ServerModel)
				for _, model := range analysis.TargetModels {
					if strings.Contains(docModelLower, strings.ToLower(model)) {
						modelMatch = true
						break
					}
				}
				if !modelMatch {
					continue
				}
			}

			seen[section.ID] = true
			scored = append(scored, &ScoredSection{
				Section: section,
				Score:   score,
				Reason:  "SKU table: " + section.Heading + " (" + strconv.Itoa(skuCount) + " SKUs)",
			})
		}
	}

	// Sort by score descending
	sort.Slice(scored, func(i, j int) bool {
		return scored[i].Score > scored[j].Score
	})

	// Limit to maxSections
	if len(scored) > maxSections {
		scored = scored[:maxSections]
	}

	return scored
}

// extractKeywords extracts significant keywords from a query
func extractKeywords(query string) []string {
	// Common stop words to filter out
	stopWords := map[string]bool{
		"the": true, "a": true, "an": true, "is": true, "are": true,
		"what": true, "which": true, "how": true, "why": true,
		"can": true, "do": true, "does": true, "for": true, "to": true,
		"in": true, "on": true, "at": true, "with": true, "by": true,
		"i": true, "me": true, "my": true, "you": true, "your": true,
		"this": true, "that": true, "these": true, "those": true,
		"and": true, "or": true, "but": true, "not": true,
	}

	words := strings.Fields(strings.ToLower(query))
	var keywords []string

	for _, word := range words {
		// Clean punctuation
		word = strings.Trim(word, "?.,!:;\"'")

		// Skip short words and stop words
		if len(word) < 3 || stopWords[word] {
			continue
		}

		keywords = append(keywords, word)
	}

	return keywords
}

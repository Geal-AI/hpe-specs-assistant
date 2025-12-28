package pipeline

import (
	"testing"

	"hpe-specs/pkg/models"
)

func TestAnalyzer_ExtractModels(t *testing.T) {
	a := NewAnalyzer()

	tests := []struct {
		query    string
		expected []string
	}{
		{"What processors are supported on DL380 Gen12?", []string{"DL380 Gen12"}},
		{"Compare DL380 Gen12 vs DL345 Gen12", []string{"DL380 Gen12", "DL345 Gen12"}},
		{"What is the DL380Gen12 memory capacity?", []string{"DL380 Gen12"}},
		{"Tell me about DL380 Gen 12", []string{"DL380 Gen12"}},
		{"No server mentioned here", []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			analysis := a.Analyze(tt.query)
			if len(analysis.TargetModels) != len(tt.expected) {
				t.Errorf("expected %d models, got %d: %v", len(tt.expected), len(analysis.TargetModels), analysis.TargetModels)
				return
			}
			// Check that all expected models are found (order may vary)
			for _, exp := range tt.expected {
				found := false
				for _, got := range analysis.TargetModels {
					if got == exp {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("expected model %q not found in %v", exp, analysis.TargetModels)
				}
			}
		})
	}
}

func TestAnalyzer_ExtractCategories(t *testing.T) {
	a := NewAnalyzer()

	tests := []struct {
		query    string
		expected models.Category
		notMatch models.Category
	}{
		{"What processors are supported?", models.CategoryProcessor, models.CategoryNetworking},
		{"List memory options", models.CategoryMemory, models.CategoryProcessor},
		{"What GPUs can I use?", models.CategoryGPU, models.CategoryMemory},
		{"Network adapter options", models.CategoryNetworking, models.CategoryGPU},
		{"Storage drive configurations", models.CategoryStorage, models.CategoryNetworking},
		{"Power supply options", models.CategoryPower, models.CategoryStorage},
	}

	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			analysis := a.Analyze(tt.query)

			found := false
			for _, cat := range analysis.Categories {
				if cat == tt.expected {
					found = true
				}
				if cat == tt.notMatch {
					t.Errorf("query %q should NOT match category %s", tt.query, tt.notMatch)
				}
			}
			if !found {
				t.Errorf("query %q should match category %s, got %v", tt.query, tt.expected, analysis.Categories)
			}
		})
	}
}

func TestAnalyzer_WordBoundaryMatching(t *testing.T) {
	a := NewAnalyzer()

	// "supported" should NOT match "port" (networking keyword)
	analysis := a.Analyze("What processors are supported?")

	for _, cat := range analysis.Categories {
		if cat == models.CategoryNetworking {
			t.Errorf("'supported' should not match networking category (contains 'port')")
		}
	}
}

func TestAnalyzer_DetectIntent(t *testing.T) {
	a := NewAnalyzer()

	tests := []struct {
		query    string
		expected models.Intent
	}{
		{"Compare DL380 vs DL345", models.IntentCompare},
		{"List all memory options", models.IntentList},
		{"What are the available GPUs?", models.IntentList},
		{"What is DDR5?", models.IntentExplain},
		{"Can I use 64GB DIMMs with this processor?", models.IntentConfigure},
		{"Is 350W TDP supported?", models.IntentConfigure},
		{"Which memory should I choose?", models.IntentRecommend},
		{"Recommend a processor", models.IntentRecommend},
	}

	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			analysis := a.Analyze(tt.query)
			if analysis.Intent != tt.expected {
				t.Errorf("query %q: expected intent %s, got %s", tt.query, tt.expected, analysis.Intent)
			}
		})
	}
}

func TestAnalyzer_ExtractEntities(t *testing.T) {
	a := NewAnalyzer()

	tests := []struct {
		query      string
		entityType models.EntityType
		expected   string
	}{
		{"What is P71122-B21?", models.EntitySKU, "P71122-B21"},
		{"I need 64GB memory", models.EntityCapacity, "64"},
		{"Looking for 6400 MT/s memory", models.EntitySpeed, "6400"},
		{"Need a 96 core processor", models.EntityCores, "96"},
		{"350W TDP processor", models.EntityWattage, "350"},
	}

	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			analysis := a.Analyze(tt.query)

			found := false
			for _, entity := range analysis.Entities {
				if entity.Type == tt.entityType && entity.Value == tt.expected {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("query %q: expected entity {%s: %s}, got %v", tt.query, tt.entityType, tt.expected, analysis.Entities)
			}
		})
	}
}

func TestMatchesWholeWord(t *testing.T) {
	tests := []struct {
		query    string
		keyword  string
		expected bool
	}{
		{"what processors are supported", "processor", false}, // "processors" has trailing 's'
		{"what processors are supported", "processors", true},
		{"what processors are supported", "port", false}, // "supported" contains "port" but not as word
		{"what processors are supported", "supported", true},
		{"network adapter", "network", true},
		{"networking options", "network", false}, // "networking" has trailing "ing"
		{"networking options", "networking", true},
		{"the port is open", "port", true},
		{"heat sink options", "heat sink", true}, // multi-word
	}

	for _, tt := range tests {
		t.Run(tt.keyword+" in "+tt.query, func(t *testing.T) {
			got := matchesWholeWord(tt.query, tt.keyword)
			if got != tt.expected {
				t.Errorf("matchesWholeWord(%q, %q) = %v, want %v", tt.query, tt.keyword, got, tt.expected)
			}
		})
	}
}

package docs

import (
	"testing"

	"hpe-specs/pkg/models"
)

func TestParseHeading(t *testing.T) {
	parser := NewParser()

	content := `# Test Document

## Section One

Some content here.

### Subsection

More content.

## Section Two

| SKU# | Description |
|------|-------------|
| P12345-B21 | Test Item |
| P67890-B21 | Another Item |
`

	doc, err := parser.Parse(content, "test.md")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	if doc.Title != "Test Document" {
		t.Errorf("Expected title 'Test Document', got '%s'", doc.Title)
	}

	// H1 is root, H2s are children of H1
	if len(doc.Sections) != 1 { // Only H1 is top-level
		t.Errorf("Expected 1 top-level section, got %d", len(doc.Sections))
	}

	if len(doc.AllSections) != 4 { // H1, H2, H3, H2
		t.Errorf("Expected 4 total sections, got %d", len(doc.AllSections))
	}
}

func TestExtractSKUs(t *testing.T) {
	tests := []struct {
		content  string
		minCount int // Minimum expected SKUs (some patterns may match more)
	}{
		{
			content:  "SKU P12345-B21 is available",
			minCount: 1,
		},
		{
			content:  "Options: P12345-B21, P67890-B21, and 123456-B21",
			minCount: 3,
		},
		{
			content:  "No SKUs here",
			minCount: 0,
		},
	}

	for _, tt := range tests {
		skus := extractSKUs(tt.content)
		if len(skus) < tt.minCount {
			t.Errorf("Expected at least %d SKUs, got %d for content: %s", tt.minCount, len(skus), tt.content)
		}
	}
}

func TestExtractRuleIDs(t *testing.T) {
	tests := []struct {
		content  string
		expected int
	}{
		{
			content:  "Rule #23 applies here",
			expected: 1,
		},
		{
			content:  "Rules 1, 2, 3, 5, 6 apply",
			expected: 0, // These don't match the pattern
		},
		{
			content:  "ID: 45 and Rule: 67",
			expected: 2,
		},
	}

	for _, tt := range tests {
		rules := extractRuleIDs(tt.content)
		if len(rules) != tt.expected {
			t.Errorf("Expected %d rules, got %d for content: %s", tt.expected, len(rules), tt.content)
		}
	}
}

func TestParseTableRow(t *testing.T) {
	tests := []struct {
		row      string
		expected []string
	}{
		{
			row:      "| A | B | C |",
			expected: []string{"A", "B", "C"},
		},
		{
			row:      "| Item 1 | Item 2 |",
			expected: []string{"Item 1", "Item 2"},
		},
	}

	for _, tt := range tests {
		cells := parseTableRow(tt.row)
		if len(cells) != len(tt.expected) {
			t.Errorf("Expected %d cells, got %d for row: %s", len(tt.expected), len(cells), tt.row)
		}
		for i, cell := range cells {
			if cell != tt.expected[i] {
				t.Errorf("Expected cell %d to be '%s', got '%s'", i, tt.expected[i], cell)
			}
		}
	}
}

func TestClassifySection(t *testing.T) {
	section := &models.Section{
		Heading:   "Processor Options",
		PlainText: "Intel Xeon processors with up to 144 cores and 350W TDP",
	}

	cats := classifySection(section)

	hasProcessor := false
	for _, cat := range cats {
		if cat == models.CategoryProcessor {
			hasProcessor = true
			break
		}
	}

	if !hasProcessor {
		t.Error("Expected section to be classified as processor category")
	}
}

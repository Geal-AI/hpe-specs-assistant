package docs

import (
	"crypto/md5"
	"fmt"
	"regexp"
	"strings"

	"hpe-specs/pkg/models"
)

var (
	// Regex patterns for parsing
	headingRegex  = regexp.MustCompile(`^(#{1,6})\s+(.+)$`)
	skuRegex      = regexp.MustCompile(`\b[A-Z]?\d{5,6}-B21\b`)
	skuRegexAlt   = regexp.MustCompile(`\b[A-Z]\d{4,5}[A-Z]?\b`) // For SKUs like S0K89C, R8M41A
	tableRowRegex = regexp.MustCompile(`^\|(.+)\|$`)
	tableSepRegex = regexp.MustCompile(`^\|[-:\s|]+\|$`)
	ruleIDRegex   = regexp.MustCompile(`(?:Rule|ID|rule)\s*[#:]?\s*(\d+)`)
	capacityRegex = regexp.MustCompile(`\b(\d+(?:\.\d+)?)\s*(GB|TB|MB)\b`)
	speedRegex    = regexp.MustCompile(`\b(\d+)\s*(MT/s|GHz|MHz|Gb|GbE|GT/s)\b`)
	modelRegex    = regexp.MustCompile(`\b(DL\d{3}|ML\d{3})\s*(Gen\s*\d+)?\b`)
)

// Parser handles parsing of markdown specification documents
type Parser struct{}

// NewParser creates a new markdown parser
func NewParser() *Parser {
	return &Parser{}
}

// Parse parses a markdown document and returns a Document
func (p *Parser) Parse(content string, filename string) (*models.Document, error) {
	lines := strings.Split(content, "\n")

	doc := &models.Document{
		ID:          filename,
		Sections:    make([]*models.Section, 0),
		AllSections: make([]*models.Section, 0),
		SKUIndex:    make(map[string]*models.Section),
	}

	// Parse sections
	var currentSection *models.Section
	var sectionStack []*models.Section
	var contentBuilder strings.Builder
	var inTable bool
	var tableHeaders []string
	var tableRows [][]string

	flushContent := func() {
		if currentSection != nil {
			currentSection.Content = strings.TrimSpace(contentBuilder.String())
			currentSection.PlainText = stripMarkdown(currentSection.Content)
			currentSection.SKUs = extractSKUs(currentSection.Content)
			currentSection.RuleIDs = extractRuleIDs(currentSection.Content)
			currentSection.Categories = classifySection(currentSection)

			// Index SKUs
			for _, sku := range currentSection.SKUs {
				doc.SKUIndex[sku] = currentSection
			}
		}
		contentBuilder.Reset()
	}

	flushTable := func() {
		if currentSection != nil && len(tableHeaders) > 0 {
			table := &models.Table{
				Headers: tableHeaders,
				Rows:    tableRows,
			}
			currentSection.Tables = append(currentSection.Tables, table)
		}
		tableHeaders = nil
		tableRows = nil
		inTable = false
	}

	for _, line := range lines {
		// Check for heading
		if match := headingRegex.FindStringSubmatch(line); match != nil {
			flushContent()
			flushTable()

			level := len(match[1])
			heading := strings.TrimSpace(match[2])

			// Create new section
			section := &models.Section{
				ID:         generateSectionID(filename, heading),
				DocumentID: filename,
				Heading:    heading,
				Level:      level,
				Tables:     make([]*models.Table, 0),
				Children:   make([]*models.Section, 0),
			}

			// Build path and set parent
			for len(sectionStack) > 0 && sectionStack[len(sectionStack)-1].Level >= level {
				sectionStack = sectionStack[:len(sectionStack)-1]
			}

			if len(sectionStack) > 0 {
				parent := sectionStack[len(sectionStack)-1]
				section.Parent = parent
				parent.Children = append(parent.Children, section)

				// Build path
				section.Path = make([]string, len(parent.Path)+1)
				copy(section.Path, parent.Path)
				section.Path[len(parent.Path)] = heading
			} else {
				section.Path = []string{heading}
				doc.Sections = append(doc.Sections, section)
			}

			// Set document title from first H1
			if level == 1 && doc.Title == "" {
				doc.Title = heading
				doc.ServerModel = extractServerModel(heading)
			}

			sectionStack = append(sectionStack, section)
			currentSection = section
			doc.AllSections = append(doc.AllSections, section)
			continue
		}

		// Check for table
		if tableRowRegex.MatchString(line) {
			if tableSepRegex.MatchString(line) {
				// Table separator - skip but mark we're in a table
				inTable = true
				continue
			}

			cells := parseTableRow(line)
			if !inTable && len(tableHeaders) == 0 {
				// This is the header row
				tableHeaders = cells
			} else if inTable {
				// This is a data row
				tableRows = append(tableRows, cells)
			}
			contentBuilder.WriteString(line)
			contentBuilder.WriteString("\n")
			continue
		}

		// Regular content line
		if inTable && !tableRowRegex.MatchString(line) {
			flushTable()
		}
		contentBuilder.WriteString(line)
		contentBuilder.WriteString("\n")
	}

	// Flush final content
	flushContent()
	flushTable()

	return doc, nil
}

// parseTableRow extracts cells from a markdown table row
func parseTableRow(line string) []string {
	// Remove leading and trailing pipes
	line = strings.Trim(line, "|")
	parts := strings.Split(line, "|")

	cells := make([]string, len(parts))
	for i, part := range parts {
		cells[i] = strings.TrimSpace(part)
	}
	return cells
}

// generateSectionID creates a unique section ID
func generateSectionID(docID, heading string) string {
	hash := md5.Sum([]byte(docID + heading))
	return fmt.Sprintf("%s_%x", strings.ToLower(strings.ReplaceAll(docID, " ", "_")), hash[:4])
}

// extractSKUs extracts all SKU numbers from content
func extractSKUs(content string) []string {
	skuMap := make(map[string]bool)

	// Standard B21 SKUs
	matches := skuRegex.FindAllString(content, -1)
	for _, m := range matches {
		skuMap[m] = true
	}

	// Alternative format SKUs (like S0K89C)
	altMatches := skuRegexAlt.FindAllString(content, -1)
	for _, m := range altMatches {
		// Filter out false positives (must be uppercase)
		if strings.ToUpper(m) == m && len(m) >= 5 {
			skuMap[m] = true
		}
	}

	skus := make([]string, 0, len(skuMap))
	for sku := range skuMap {
		skus = append(skus, sku)
	}
	return skus
}

// extractRuleIDs extracts rule IDs from content
func extractRuleIDs(content string) []string {
	matches := ruleIDRegex.FindAllStringSubmatch(content, -1)
	ruleMap := make(map[string]bool)
	for _, m := range matches {
		if len(m) > 1 {
			ruleMap[m[1]] = true
		}
	}

	rules := make([]string, 0, len(ruleMap))
	for rule := range ruleMap {
		rules = append(rules, rule)
	}
	return rules
}

// extractServerModel extracts the server model from a title
func extractServerModel(title string) string {
	match := modelRegex.FindString(title)
	if match != "" {
		return match
	}

	// Try to find model patterns in the title
	if strings.Contains(title, "DL380") {
		return "DL380 Gen12"
	}
	if strings.Contains(title, "DL345") {
		return "DL345 Gen12"
	}
	if strings.Contains(title, "DL360") {
		return "DL360 Gen12"
	}

	return ""
}

// stripMarkdown removes markdown formatting from text
func stripMarkdown(content string) string {
	// Remove code blocks
	content = regexp.MustCompile("```[\\s\\S]*?```").ReplaceAllString(content, "")
	content = regexp.MustCompile("`[^`]+`").ReplaceAllString(content, "")

	// Remove bold/italic
	content = regexp.MustCompile(`\*\*([^*]+)\*\*`).ReplaceAllString(content, "$1")
	content = regexp.MustCompile(`\*([^*]+)\*`).ReplaceAllString(content, "$1")
	content = regexp.MustCompile(`__([^_]+)__`).ReplaceAllString(content, "$1")
	content = regexp.MustCompile(`_([^_]+)_`).ReplaceAllString(content, "$1")

	// Remove links but keep text
	content = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`).ReplaceAllString(content, "$1")

	// Remove images
	content = regexp.MustCompile(`!\[([^\]]*)\]\([^)]+\)`).ReplaceAllString(content, "")

	// Remove HTML tags
	content = regexp.MustCompile(`<[^>]+>`).ReplaceAllString(content, "")

	return content
}

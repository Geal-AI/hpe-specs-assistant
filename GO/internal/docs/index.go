package docs

import (
	"embed"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"hpe-specs/pkg/models"
)

// Index holds the parsed documents and provides search capabilities
type Index struct {
	Documents     map[string]*models.Document           // docID -> Document
	SKUIndex      map[string][]*models.Section          // SKU -> sections containing it
	CategoryIndex map[models.Category][]*models.Section // category -> sections
	ModelIndex    map[string]*models.Document           // model name -> Document
	parser        *Parser
}

// NewIndex creates a new document index
func NewIndex() *Index {
	return &Index{
		Documents:     make(map[string]*models.Document),
		SKUIndex:      make(map[string][]*models.Section),
		CategoryIndex: make(map[models.Category][]*models.Section),
		ModelIndex:    make(map[string]*models.Document),
		parser:        NewParser(),
	}
}

// LoadFromFS loads all markdown files from an embedded filesystem
func (idx *Index) LoadFromFS(fsys embed.FS, dir string) error {
	return fs.WalkDir(fsys, dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}

		content, err := fs.ReadFile(fsys, path)
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}

		filename := filepath.Base(path)
		doc, err := idx.parser.Parse(string(content), filename)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}

		idx.addDocument(doc)
		return nil
	})
}

// addDocument adds a document to all indexes
func (idx *Index) addDocument(doc *models.Document) {
	idx.Documents[doc.ID] = doc

	// Index by model name
	if doc.ServerModel != "" {
		idx.ModelIndex[doc.ServerModel] = doc
		// Also index normalized versions
		normalized := strings.ToUpper(strings.ReplaceAll(doc.ServerModel, " ", ""))
		idx.ModelIndex[normalized] = doc
	}

	// Index all sections
	for _, section := range doc.AllSections {
		// Index by SKU
		for _, sku := range section.SKUs {
			idx.SKUIndex[sku] = append(idx.SKUIndex[sku], section)
		}

		// Index by category
		for _, cat := range section.Categories {
			idx.CategoryIndex[cat] = append(idx.CategoryIndex[cat], section)
		}
	}
}

// GetDocument returns a document by ID
func (idx *Index) GetDocument(id string) *models.Document {
	return idx.Documents[id]
}

// GetDocumentByModel returns a document by server model name
func (idx *Index) GetDocumentByModel(model string) *models.Document {
	// Try exact match first
	if doc, ok := idx.ModelIndex[model]; ok {
		return doc
	}

	// Try normalized match
	normalized := strings.ToUpper(strings.ReplaceAll(model, " ", ""))
	if doc, ok := idx.ModelIndex[normalized]; ok {
		return doc
	}

	// Try partial match
	modelUpper := strings.ToUpper(model)
	for key, doc := range idx.ModelIndex {
		if strings.Contains(strings.ToUpper(key), modelUpper) {
			return doc
		}
	}

	return nil
}

// GetSectionsBySKU returns all sections that reference a SKU
func (idx *Index) GetSectionsBySKU(sku string) []*models.Section {
	return idx.SKUIndex[sku]
}

// GetSectionsByCategory returns all sections in a category
func (idx *Index) GetSectionsByCategory(cat models.Category) []*models.Section {
	return idx.CategoryIndex[cat]
}

// GetSectionsByCategoryForModel returns sections in a category for a specific model
func (idx *Index) GetSectionsByCategoryForModel(cat models.Category, model string) []*models.Section {
	doc := idx.GetDocumentByModel(model)
	if doc == nil {
		return nil
	}

	var result []*models.Section
	for _, section := range doc.AllSections {
		for _, c := range section.Categories {
			if c == cat {
				result = append(result, section)
				break
			}
		}
	}
	return result
}

// SearchSections searches for sections matching a query
func (idx *Index) SearchSections(query string) []*models.Section {
	queryLower := strings.ToLower(query)
	var results []*models.Section

	for _, doc := range idx.Documents {
		for _, section := range doc.AllSections {
			// Check heading
			if strings.Contains(strings.ToLower(section.Heading), queryLower) {
				results = append(results, section)
				continue
			}

			// Check content
			if strings.Contains(strings.ToLower(section.PlainText), queryLower) {
				results = append(results, section)
			}
		}
	}

	return results
}

// GetAllModels returns a list of all server models
func (idx *Index) GetAllModels() []string {
	seen := make(map[string]bool)
	var models []string

	for _, doc := range idx.Documents {
		if doc.ServerModel != "" && !seen[doc.ServerModel] {
			models = append(models, doc.ServerModel)
			seen[doc.ServerModel] = true
		}
	}

	return models
}

// Stats returns statistics about the index
func (idx *Index) Stats() map[string]int {
	return map[string]int{
		"documents":  len(idx.Documents),
		"sections":   idx.countSections(),
		"skus":       len(idx.SKUIndex),
		"categories": len(idx.CategoryIndex),
	}
}

func (idx *Index) countSections() int {
	count := 0
	for _, doc := range idx.Documents {
		count += len(doc.AllSections)
	}
	return count
}

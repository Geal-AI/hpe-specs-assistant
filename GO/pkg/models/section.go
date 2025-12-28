package models

// Category represents a classification category for document sections
type Category string

const (
	CategoryProcessor     Category = "processor"
	CategoryMemory        Category = "memory"
	CategoryStorage       Category = "storage"
	CategoryNetworking    Category = "networking"
	CategoryGPU           Category = "gpu"
	CategoryPower         Category = "power"
	CategoryCooling       Category = "cooling"
	CategoryConfiguration Category = "configuration"
	CategoryOverview      Category = "overview"
	CategoryChassis       Category = "chassis"
	CategorySecurity      Category = "security"
	CategoryManagement    Category = "management"
	CategoryRiser         Category = "riser"
	CategoryBoot          Category = "boot"
)

// Table represents a markdown table extracted from a document
type Table struct {
	Headers []string   // Column headers
	Rows    [][]string // Table data rows
}

// Section represents a parsed section from a specification document
type Section struct {
	ID         string     // Unique identifier (doc_heading_hash)
	DocumentID string     // Parent document identifier
	Heading    string     // Section heading text
	Level      int        // Heading level (1-6)
	Path       []string   // Breadcrumb path from root
	Content    string     // Raw markdown content
	PlainText  string     // Content without markdown formatting
	Categories []Category // Classified categories
	Tables     []*Table   // Extracted tables
	SKUs       []string   // Referenced SKU numbers
	RuleIDs    []string   // Referenced rule IDs
	Children   []*Section // Nested sections
	Parent     *Section   // Parent section (nil for root)
}

// Document represents a parsed specification document
type Document struct {
	ID          string              // Document identifier (filename)
	Title       string              // Document title (first H1)
	ServerModel string              // Server model (e.g., "DL380 Gen12")
	Sections    []*Section          // Top-level sections
	AllSections []*Section          // Flattened list of all sections
	SKUIndex    map[string]*Section // SKU to section mapping
}

// GetSection returns a section by ID
func (d *Document) GetSection(id string) *Section {
	for _, s := range d.AllSections {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// GetSectionsBySKU returns all sections that reference a given SKU
func (d *Document) GetSectionsBySKU(sku string) []*Section {
	var result []*Section
	for _, s := range d.AllSections {
		for _, skuRef := range s.SKUs {
			if skuRef == sku {
				result = append(result, s)
				break
			}
		}
	}
	return result
}

// GetSectionsByCategory returns all sections matching a category
func (d *Document) GetSectionsByCategory(cat Category) []*Section {
	var result []*Section
	for _, s := range d.AllSections {
		for _, c := range s.Categories {
			if c == cat {
				result = append(result, s)
				break
			}
		}
	}
	return result
}

package docs

import (
	"strings"

	"hpe-specs/pkg/models"
)

// CategoryPatterns maps categories to keywords that identify them
var CategoryPatterns = map[models.Category][]string{
	models.CategoryProcessor: {
		"processor", "cpu", "xeon", "epyc", "heat sink", "heatsink",
		"tdp", "cores", "threads", "socket", "turbo", "frequency",
		"granite rapids", "sierra forest", "turin", "birch stream",
	},
	models.CategoryMemory: {
		"memory", "dimm", "ddr5", "ddr4", "rdimm", "ram",
		"dpc", "channel", "capacity", "mt/s", "smart memory",
	},
	models.CategoryStorage: {
		"storage", "drive", "hdd", "ssd", "nvme", "sas", "sata",
		"edsff", "backplane", "cage", "controller", "raid",
		"vroc", "hard drive", "u.3", "u.2", "e3.s",
	},
	models.CategoryNetworking: {
		"network", "ethernet", "ocp", "infiniband", "nic",
		"gbe", "sfp", "adapter", "qsfp", "base-t", "broadcom",
		"mellanox", "intel e810", "fibre channel", "hba",
	},
	models.CategoryGPU: {
		"gpu", "graphics", "accelerator", "nvidia",
		"double-wide", "single-wide", "l40", "l4", "h100",
	},
	models.CategoryPower: {
		"power", "psu", "supply", "watt", "flex slot",
		"platinum", "titanium", "48vdc",
	},
	models.CategoryCooling: {
		"fan", "cooling", "thermal", "dlc", "liquid",
		"standard fan", "high performance fan", "ambient",
	},
	models.CategoryConfiguration: {
		"configuration", "cto", "rules", "smart chassis",
		"fio", "bundle", "configure-to-order",
	},
	models.CategoryOverview: {
		"overview", "features", "comparison", "specifications",
		"new features", "technical specifications",
	},
	models.CategoryChassis: {
		"chassis", "form factor", "dimension", "weight",
		"front", "rear", "middle", "box", "lff", "sff",
	},
	models.CategorySecurity: {
		"security", "tpm", "fips", "sed", "encryption",
		"trusted", "intrusion",
	},
	models.CategoryManagement: {
		"management", "ilo", "redfish", "ipmi", "ilo7", "ilo6",
	},
	models.CategoryRiser: {
		"riser", "pcie slot", "expansion slot", "primary riser",
		"secondary riser", "tertiary riser",
	},
	models.CategoryBoot: {
		"boot", "ns204i", "wondermiddel", "m.2", "boot device",
	},
}

// classifySection determines the categories for a section
func classifySection(section *models.Section) []models.Category {
	categories := make(map[models.Category]int)

	// Combine heading and content for analysis
	text := strings.ToLower(section.Heading + " " + section.PlainText)

	// Score each category based on keyword matches
	for cat, keywords := range CategoryPatterns {
		score := 0
		for _, keyword := range keywords {
			if strings.Contains(text, keyword) {
				score++
				// Boost score if keyword is in heading
				if strings.Contains(strings.ToLower(section.Heading), keyword) {
					score += 2
				}
			}
		}
		if score > 0 {
			categories[cat] = score
		}
	}

	// Convert to slice, keeping categories with score > 0
	result := make([]models.Category, 0, len(categories))
	for cat := range categories {
		result = append(result, cat)
	}

	return result
}

// GetCategoryDescription returns a human-readable description of a category
func GetCategoryDescription(cat models.Category) string {
	descriptions := map[models.Category]string{
		models.CategoryProcessor:     "Processor and CPU options",
		models.CategoryMemory:        "Memory and DIMM options",
		models.CategoryStorage:       "Storage drives and controllers",
		models.CategoryNetworking:    "Network adapters and connectivity",
		models.CategoryGPU:           "GPU and graphics accelerators",
		models.CategoryPower:         "Power supplies and power options",
		models.CategoryCooling:       "Cooling and thermal management",
		models.CategoryConfiguration: "Configuration rules and options",
		models.CategoryOverview:      "Product overview and features",
		models.CategoryChassis:       "Chassis and form factor",
		models.CategorySecurity:      "Security features and options",
		models.CategoryManagement:    "Management and monitoring",
		models.CategoryRiser:         "PCIe risers and expansion slots",
		models.CategoryBoot:          "Boot devices and options",
	}

	if desc, ok := descriptions[cat]; ok {
		return desc
	}
	return string(cat)
}

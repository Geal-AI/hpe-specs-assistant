// geal-pack is a CLI tool for creating and managing Geal.AI knowledge packs
package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hpe-specs/internal/knowledge"
	"hpe-specs/internal/license"

	"github.com/spf13/cobra"
	_ "modernc.org/sqlite"
)

var (
	vault       string
	op          *license.OnePasswordClient
	licenseFile string
	licenseKey  string
)

func main() {
	rootCmd := &cobra.Command{
		Use:   "geal-pack",
		Short: "Geal.AI Knowledge Pack Manager",
		Long: `Create and manage encrypted knowledge packs (.gealkb) and learning files (.gealai).

Knowledge packs contain specification data and are encrypted with the license key.`,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			op = license.NewOnePasswordClient(vault)
		},
	}

	rootCmd.PersistentFlags().StringVar(&vault, "vault", license.DefaultVault, "1Password vault name")
	rootCmd.PersistentFlags().StringVar(&licenseFile, "license-file", "", "Path to license key file")
	rootCmd.PersistentFlags().StringVar(&licenseKey, "license-key", "", "License key string")

	rootCmd.AddCommand(createCmd())
	rootCmd.AddCommand(migrateCmd())
	rootCmd.AddCommand(inspectCmd())
	rootCmd.AddCommand(infoCmd())

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

// getLicenseDataKey retrieves the data encryption key from license
func getLicenseDataKey() ([]byte, error) {
	var key license.LicenseKey

	// Try license key from flag
	if licenseKey != "" {
		key = license.LicenseKey(licenseKey)
	} else if licenseFile != "" {
		// Read from file
		data, err := os.ReadFile(licenseFile)
		if err != nil {
			return nil, fmt.Errorf("reading license file: %w", err)
		}
		key = license.LicenseKey(strings.TrimSpace(string(data)))
	} else {
		return nil, fmt.Errorf("no license provided (use --license-key or --license-file)")
	}

	// Get master key from 1Password
	mk, err := op.GetMasterKey()
	if err != nil {
		return nil, fmt.Errorf("getting master key from 1Password: %w", err)
	}

	// Parse license
	lic, err := license.Parse(key, mk)
	if err != nil {
		return nil, fmt.Errorf("parsing license: %w", err)
	}

	// Validate
	if err := lic.Validate(); err != nil {
		return nil, fmt.Errorf("license validation: %w", err)
	}

	// Derive data key
	return lic.DeriveDataKey("knowledge-pack"), nil
}

func createCmd() *cobra.Command {
	var (
		name        string
		description string
		output      string
	)

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a new empty knowledge pack",
		RunE: func(cmd *cobra.Command, args []string) error {
			if name == "" {
				return fmt.Errorf("--name is required")
			}

			dataKey, err := getLicenseDataKey()
			if err != nil {
				return err
			}

			// Create pack
			pack := knowledge.NewKnowledgePack(name, description)

			// Determine output path
			if output == "" {
				output = fmt.Sprintf("%s.gealkb", strings.ReplaceAll(strings.ToLower(name), " ", "-"))
			}

			// Save
			if err := pack.Save(output, dataKey); err != nil {
				return fmt.Errorf("saving pack: %w", err)
			}

			fmt.Printf("✓ Created knowledge pack: %s\n", output)
			fmt.Printf("  ID: %s\n", pack.ID)
			fmt.Printf("  Name: %s\n", pack.Name)

			return nil
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "Pack name (required)")
	cmd.Flags().StringVar(&description, "description", "", "Pack description")
	cmd.Flags().StringVar(&output, "output", "", "Output file path")

	return cmd
}

func migrateCmd() *cobra.Command {
	var (
		sqliteDB       string
		output         string
		learningOutput string
		name           string
	)

	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Migrate SQLite learning.db to .gealkb and .gealai format",
		RunE: func(cmd *cobra.Command, args []string) error {
			if sqliteDB == "" {
				return fmt.Errorf("--sqlite is required")
			}

			dataKey, err := getLicenseDataKey()
			if err != nil {
				return err
			}

			// Open SQLite database
			db, err := sql.Open("sqlite", sqliteDB)
			if err != nil {
				return fmt.Errorf("opening SQLite database: %w", err)
			}
			defer db.Close()

			// Create new pack
			if name == "" {
				name = "Migrated Knowledge Base"
			}
			pack := knowledge.NewKnowledgePack(name, "Migrated from SQLite")

			// Migrate model facts
			fmt.Println("Migrating model facts...")
			if err := migrateModelFacts(db, pack); err != nil {
				return fmt.Errorf("migrating model facts: %w", err)
			}
			fmt.Printf("  ✓ %d model facts\n", len(pack.ModelFacts))

			// Migrate mismatch rules
			fmt.Println("Migrating mismatch rules...")
			if err := migrateMismatchRules(db, pack); err != nil {
				return fmt.Errorf("migrating mismatch rules: %w", err)
			}
			fmt.Printf("  ✓ %d mismatch rules\n", len(pack.MismatchRules))

			// Migrate canonical Q&A
			fmt.Println("Migrating canonical Q&A...")
			if err := migrateCanonicalQA(db, pack); err != nil {
				return fmt.Errorf("migrating canonical Q&A: %w", err)
			}
			fmt.Printf("  ✓ %d canonical Q&A pairs\n", len(pack.CanonicalQA))

			// Migrate processors as components
			fmt.Println("Migrating components...")
			if err := migrateComponents(db, pack); err != nil {
				return fmt.Errorf("migrating components: %w", err)
			}
			fmt.Printf("  ✓ %d components\n", len(pack.Components))

			// Determine output path
			if output == "" {
				output = strings.TrimSuffix(sqliteDB, ".db") + ".gealkb"
			}

			// Save knowledge pack
			if err := pack.Save(output, dataKey); err != nil {
				return fmt.Errorf("saving pack: %w", err)
			}
			fmt.Printf("\n✓ Knowledge pack saved: %s\n", output)

			// Migrate learned interactions to .gealai
			fmt.Println("\nMigrating learned interactions...")
			learningPack := knowledge.NewLearningPack()
			learnedCount, err := migrateLearnedInteractions(db, learningPack)
			if err != nil {
				fmt.Printf("  ⚠ Warning: %v\n", err)
			} else if learnedCount > 0 {
				fmt.Printf("  ✓ %d learned Q&A pairs\n", learnedCount)

				// Determine learning output path
				if learningOutput == "" {
					learningOutput = strings.TrimSuffix(sqliteDB, ".db") + ".gealai"
				}

				// Save learning pack
				if err := learningPack.Save(learningOutput, dataKey); err != nil {
					return fmt.Errorf("saving learning pack: %w", err)
				}
				fmt.Printf("✓ Learning pack saved: %s\n", learningOutput)
			} else {
				fmt.Println("  (no learned interactions found)")
			}

			fmt.Printf("\n✓ Migration complete!\n")

			return nil
		},
	}

	cmd.Flags().StringVar(&sqliteDB, "sqlite", "", "Path to SQLite learning.db (required)")
	cmd.Flags().StringVar(&output, "output", "", "Output .gealkb file path")
	cmd.Flags().StringVar(&learningOutput, "learning-output", "", "Output .gealai file path for learned data")
	cmd.Flags().StringVar(&name, "name", "", "Pack name")

	return cmd
}

func migrateModelFacts(db *sql.DB, pack *knowledge.KnowledgePack) error {
	rows, err := db.Query(`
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
		var mf knowledge.ModelFacts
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

		pack.ModelFacts[mf.ModelName] = &mf
	}

	return rows.Err()
}

func migrateMismatchRules(db *sql.DB, pack *knowledge.KnowledgePack) error {
	rows, err := db.Query(`
		SELECT id, rule_name, description, trigger_pattern, applies_to_model,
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
		var mr knowledge.MismatchRule
		var desc, appliesToModel sql.NullString

		err := rows.Scan(&mr.ID, &mr.RuleName, &desc, &mr.TriggerPattern,
			&appliesToModel, &mr.CorrectionType, &mr.CorrectionMessage, &mr.Priority)
		if err != nil {
			return err
		}

		if desc.Valid {
			mr.Description = desc.String
		}
		if appliesToModel.Valid {
			mr.AppliesToModel = appliesToModel.String
		}

		pack.MismatchRules = append(pack.MismatchRules, &mr)
	}

	return rows.Err()
}

func migrateCanonicalQA(db *sql.DB, pack *knowledge.KnowledgePack) error {
	rows, err := db.Query(`
		SELECT id, question_normalized, category, model_scope,
		       answer_text, answer_source, confidence
		FROM canonical_questions
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var ca knowledge.CanonicalAnswer
		var modelScope, source sql.NullString

		err := rows.Scan(&ca.ID, &ca.QuestionNorm, &ca.Category, &modelScope,
			&ca.Answer, &source, &ca.Confidence)
		if err != nil {
			return err
		}

		if modelScope.Valid {
			ca.ModelScope = modelScope.String
		}
		if source.Valid {
			ca.Source = source.String
		}

		// Use normalized question as key
		pack.CanonicalQA[ca.QuestionNorm] = &ca
	}

	return rows.Err()
}

func migrateComponents(db *sql.DB, pack *knowledge.KnowledgePack) error {
	// Migrate processors
	rows, err := db.Query(`
		SELECT sku, model_name, brand, family, cores, threads,
		       base_freq_ghz, turbo_freq_ghz, tdp_watts, generation, supported_models
		FROM known_processors
	`)
	if err != nil {
		// Table might not exist, that's okay
		return nil
	}
	defer rows.Close()

	for rows.Next() {
		var sku, modelName, brand, family string
		var cores, threads sql.NullInt64
		var baseFreq, turboFreq sql.NullFloat64
		var tdp sql.NullInt64
		var generation, supportedModels sql.NullString

		err := rows.Scan(&sku, &modelName, &brand, &family, &cores, &threads,
			&baseFreq, &turboFreq, &tdp, &generation, &supportedModels)
		if err != nil {
			return err
		}

		comp := &knowledge.Component{
			SKU:  sku,
			Type: "processor",
			Name: fmt.Sprintf("%s %s %s", brand, family, modelName),
			Specs: map[string]string{
				"brand":  brand,
				"family": family,
				"model":  modelName,
			},
		}

		if cores.Valid {
			comp.Specs["cores"] = fmt.Sprintf("%d", cores.Int64)
		}
		if threads.Valid {
			comp.Specs["threads"] = fmt.Sprintf("%d", threads.Int64)
		}
		if baseFreq.Valid {
			comp.Specs["base_freq_ghz"] = fmt.Sprintf("%.2f", baseFreq.Float64)
		}
		if turboFreq.Valid {
			comp.Specs["turbo_freq_ghz"] = fmt.Sprintf("%.2f", turboFreq.Float64)
		}
		if tdp.Valid {
			comp.Specs["tdp_watts"] = fmt.Sprintf("%d", tdp.Int64)
		}
		if generation.Valid {
			comp.Specs["generation"] = generation.String
		}

		pack.Components[sku] = comp
	}

	return rows.Err()
}

// migrateLearnedInteractions migrates learned_interactions table to LearnedQA
func migrateLearnedInteractions(db *sql.DB, lp *knowledge.LearningPack) (int, error) {
	// Only include 'canonical' and 'direct' sources - these are the most reliable
	// 'model_facts' and 'mismatch' answers are too generic and can match wrong questions
	rows, err := db.Query(`
		SELECT question_normalized, answer_text, answer_source
		FROM learned_interactions
		WHERE answer_source IN ('canonical', 'direct')
		  AND answer_text IS NOT NULL
		  AND LENGTH(answer_text) > 20
	`)
	if err != nil {
		return 0, fmt.Errorf("querying learned_interactions: %w", err)
	}
	defer rows.Close()

	count := 0
	now := time.Now().UTC()

	for rows.Next() {
		var questionNorm, answer, source string
		if err := rows.Scan(&questionNorm, &answer, &source); err != nil {
			continue
		}

		// Use normalized question as key (same as knowledge store)
		if _, exists := lp.LearnedQA[questionNorm]; !exists {
			lp.LearnedQA[questionNorm] = &knowledge.LearnedAnswer{
				QuestionNorm: questionNorm,
				Answer:       answer,
				HitCount:     1,
				FirstSeen:    now,
				LastSeen:     now,
				Confidence:   0.8, // High confidence for canonical/direct answers
				Verified:     true,
			}
			count++
		}
	}

	return count, rows.Err()
}

func inspectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "inspect [file]",
		Short: "Inspect a knowledge pack or learning file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := args[0]
			ext := strings.ToLower(filepath.Ext(path))

			dataKey, err := getLicenseDataKey()
			if err != nil {
				return err
			}

			switch ext {
			case ".gealkb":
				pack, err := knowledge.LoadKnowledgePack(path, dataKey)
				if err != nil {
					return fmt.Errorf("loading pack: %w", err)
				}

				fmt.Printf("Knowledge Pack: %s\n", path)
				fmt.Printf("  ID:          %s\n", pack.ID)
				fmt.Printf("  Name:        %s\n", pack.Name)
				fmt.Printf("  Description: %s\n", pack.Description)
				fmt.Printf("  Version:     %s\n", pack.Version)
				fmt.Printf("  Created:     %s\n", pack.Created.Format("2006-01-02 15:04:05"))
				fmt.Printf("  Updated:     %s\n", pack.Updated.Format("2006-01-02 15:04:05"))
				fmt.Println("\nContents:")
				for k, v := range pack.Stats() {
					fmt.Printf("  %-15s %d\n", k+":", v)
				}

			case ".gealai":
				lp, err := knowledge.LoadLearningPack(path, dataKey)
				if err != nil {
					return fmt.Errorf("loading learning pack: %w", err)
				}

				fmt.Printf("Learning Pack: %s\n", path)
				fmt.Printf("  ID:      %s\n", lp.ID)
				fmt.Printf("  Created: %s\n", lp.Created.Format("2006-01-02 15:04:05"))
				fmt.Printf("  Updated: %s\n", lp.Updated.Format("2006-01-02 15:04:05"))
				fmt.Println("\nStatistics:")
				for k, v := range lp.Stats() {
					fmt.Printf("  %-15s %d\n", k+":", v)
				}

			default:
				return fmt.Errorf("unknown file type: %s (expected .gealkb or .gealai)", ext)
			}

			return nil
		},
	}

	return cmd
}

func infoCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "info [file]",
		Short: "Show file header info without decryption",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := args[0]

			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()

			// Read magic bytes
			magic := make([]byte, 8)
			if _, err := f.Read(magic); err != nil {
				return err
			}

			magicStr := string(magic)
			var fileType string
			switch magicStr {
			case "GEALKB01":
				fileType = "Knowledge Pack (.gealkb)"
			case "GEALAI01":
				fileType = "Learning Pack (.gealai)"
			default:
				return fmt.Errorf("unknown file format: %s", magicStr)
			}

			fi, _ := f.Stat()

			fmt.Printf("File:    %s\n", path)
			fmt.Printf("Type:    %s\n", fileType)
			fmt.Printf("Size:    %d bytes\n", fi.Size())
			fmt.Printf("Magic:   %s\n", magicStr)
			fmt.Println("\n(Use 'inspect' with a valid license to view contents)")

			return nil
		},
	}

	return cmd
}

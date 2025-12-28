// geal-license is a CLI tool for managing Geal.AI licenses
package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"hpe-specs/internal/license"

	"github.com/spf13/cobra"
)

var (
	vault string
	op    *license.OnePasswordClient
)

func main() {
	rootCmd := &cobra.Command{
		Use:   "geal-license",
		Short: "Geal.AI License Manager",
		Long: `Manage Geal.AI product licenses with 1Password integration.

Licenses are stored securely in 1Password and used to encrypt
knowledge base (.gealkb) and learning data (.gealai) files.`,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			op = license.NewOnePasswordClient(vault)
		},
	}

	rootCmd.PersistentFlags().StringVar(&vault, "vault", license.DefaultVault, "1Password vault name")

	// Add commands
	rootCmd.AddCommand(initCmd())
	rootCmd.AddCommand(createCmd())
	rootCmd.AddCommand(listCmd())
	rootCmd.AddCommand(validateCmd())
	rootCmd.AddCommand(infoCmd())
	rootCmd.AddCommand(exportCmd())

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func initCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Initialize the license system (creates master key in 1Password)",
		RunE: func(cmd *cobra.Command, args []string) error {
			// Check 1Password availability
			if !op.IsAvailable() {
				return fmt.Errorf("1Password CLI not available. Please sign in with: op signin")
			}

			account, err := op.GetAccount()
			if err != nil {
				return err
			}
			fmt.Printf("Connected to 1Password as: %s\n", account)

			// Ensure vault exists
			fmt.Printf("Ensuring vault '%s' exists...\n", vault)
			if err := op.EnsureVaultExists(); err != nil {
				return err
			}
			fmt.Printf("✓ Vault '%s' ready\n", vault)

			// Check if master key exists
			existing, _ := op.GetMasterKey()
			if existing != nil {
				fmt.Printf("✓ Master key already exists (ID: %s)\n", existing.ID)
				return nil
			}

			// Generate and store master key
			fmt.Println("Generating new master key...")
			mk, err := license.GenerateMasterKey()
			if err != nil {
				return fmt.Errorf("generating master key: %w", err)
			}

			if err := op.StoreMasterKey(mk); err != nil {
				return fmt.Errorf("storing master key: %w", err)
			}

			fmt.Printf("✓ Master key created and stored (ID: %s)\n", mk.ID)
			fmt.Println("\n⚠️  Keep your 1Password vault secure - the master key is required to decrypt all licenses and data files.")

			return nil
		},
	}
}

func createCmd() *cobra.Command {
	var (
		customer   string
		email      string
		products   []string
		duration   string
		maxFiles   int
		maxEntries int
		features   []string
		hardwareID string
	)

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a new license",
		Example: `  geal-license create --customer "Acme Corp" --products hpe-proliant-gen12
  geal-license create --customer "Big Corp" --products hpe-proliant-gen12,hpe-proliant-gen11 --duration 2y`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if customer == "" {
				return fmt.Errorf("--customer is required")
			}
			if len(products) == 0 {
				return fmt.Errorf("--products is required")
			}

			// Parse duration
			dur, err := parseDuration(duration)
			if err != nil {
				return fmt.Errorf("invalid duration: %w", err)
			}

			// Get master key
			mk, err := op.GetMasterKey()
			if err != nil {
				return fmt.Errorf("getting master key: %w\nRun 'geal-license init' first", err)
			}

			// Generate license
			opts := license.GenerateOptions{
				Customer:   customer,
				Email:      email,
				Products:   products,
				Duration:   dur,
				MaxKBFiles: maxFiles,
				MaxEntries: maxEntries,
				Features:   features,
				HardwareID: hardwareID,
			}

			lic, key, err := license.Generate(mk, opts)
			if err != nil {
				return fmt.Errorf("generating license: %w", err)
			}

			// Store in 1Password
			if err := op.StoreLicense(lic, key); err != nil {
				return fmt.Errorf("storing license: %w", err)
			}

			fmt.Println("✓ License created and stored in 1Password")
			fmt.Println()
			fmt.Println(lic.String())
			fmt.Println()
			fmt.Println("License Key:")
			fmt.Println(key)

			return nil
		},
	}

	cmd.Flags().StringVar(&customer, "customer", "", "Customer name (required)")
	cmd.Flags().StringVar(&email, "email", "", "Customer email")
	cmd.Flags().StringSliceVar(&products, "products", nil, "Product IDs (comma-separated, required)")
	cmd.Flags().StringVar(&duration, "duration", "1y", "License duration (e.g., 30d, 6m, 1y, 2y)")
	cmd.Flags().IntVar(&maxFiles, "max-files", 10, "Maximum .gealkb files allowed")
	cmd.Flags().IntVar(&maxEntries, "max-entries", 50000, "Maximum total Q&A entries")
	cmd.Flags().StringSliceVar(&features, "features", nil, "Feature flags (comma-separated)")
	cmd.Flags().StringVar(&hardwareID, "hardware-id", "", "Lock to specific hardware ID")

	return cmd
}

func listCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all licenses in 1Password",
		RunE: func(cmd *cobra.Command, args []string) error {
			licenses, err := op.ListLicenses()
			if err != nil {
				return err
			}

			if len(licenses) == 0 {
				fmt.Println("No licenses found in vault.")
				return nil
			}

			fmt.Printf("Found %d license(s):\n\n", len(licenses))

			for _, l := range licenses {
				status := "✓ Valid"
				daysLeft := int(time.Until(l.ExpiresAt).Hours() / 24)
				if daysLeft < 0 {
					status = "✗ Expired"
				} else if daysLeft < 30 {
					status = fmt.Sprintf("⚠ Expires in %d days", daysLeft)
				}

				fmt.Printf("  %s\n", l.Customer)
				fmt.Printf("    ID:       %s\n", l.ID)
				fmt.Printf("    Products: %s\n", strings.Join(l.Products, ", "))
				fmt.Printf("    Expires:  %s (%s)\n", l.ExpiresAt.Format("2006-01-02"), status)
				fmt.Println()
			}

			return nil
		},
	}
}

func validateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate [license-key]",
		Short: "Validate a license key",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := license.LicenseKey(args[0])

			// Get master key
			mk, err := op.GetMasterKey()
			if err != nil {
				return fmt.Errorf("getting master key: %w", err)
			}

			// Parse and validate
			lic, err := license.Parse(key, mk)
			if err != nil {
				fmt.Println("✗ Invalid license key:", err)
				return nil
			}

			if err := lic.Validate(); err != nil {
				fmt.Println("✗ License validation failed:", err)
				fmt.Println()
				fmt.Println(lic.String())
				return nil
			}

			fmt.Println("✓ License is valid")
			fmt.Println()
			fmt.Println(lic.String())

			return nil
		},
	}
}

func infoCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "info",
		Short: "Show license system information",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !op.IsAvailable() {
				fmt.Println("1Password CLI: Not signed in")
				fmt.Println("\nSign in with: op signin")
				return nil
			}

			account, _ := op.GetAccount()
			fmt.Printf("1Password Account: %s\n", account)
			fmt.Printf("Vault: %s\n", vault)

			mk, err := op.GetMasterKey()
			if err != nil {
				fmt.Printf("Master Key: Not initialized\n")
				fmt.Println("\nRun 'geal-license init' to set up the license system.")
				return nil
			}

			fmt.Printf("Master Key ID: %s\n", mk.ID)
			fmt.Printf("Master Key Created: %s\n", mk.Created.Format("2006-01-02 15:04:05"))

			licenses, _ := op.ListLicenses()
			fmt.Printf("Licenses Stored: %d\n", len(licenses))

			return nil
		},
	}
}

func exportCmd() *cobra.Command {
	var (
		customer string
		output   string
	)

	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export a license key to a file",
		RunE: func(cmd *cobra.Command, args []string) error {
			if customer == "" {
				return fmt.Errorf("--customer is required")
			}

			l, err := op.GetLicenseByCustomer(customer)
			if err != nil {
				return err
			}

			if output == "" {
				output = fmt.Sprintf("%s.license", strings.ReplaceAll(strings.ToLower(customer), " ", "-"))
			}

			if err := os.WriteFile(output, []byte(l.LicenseKey), 0600); err != nil {
				return fmt.Errorf("writing license file: %w", err)
			}

			fmt.Printf("✓ License exported to: %s\n", output)
			return nil
		},
	}

	cmd.Flags().StringVar(&customer, "customer", "", "Customer name")
	cmd.Flags().StringVar(&output, "output", "", "Output file path")

	return cmd
}

// parseDuration parses human-friendly duration strings
func parseDuration(s string) (time.Duration, error) {
	s = strings.ToLower(strings.TrimSpace(s))

	var value int
	var unit string
	if _, err := fmt.Sscanf(s, "%d%s", &value, &unit); err != nil {
		return 0, fmt.Errorf("invalid format, use e.g., 30d, 6m, 1y")
	}

	switch unit {
	case "d", "day", "days":
		return time.Duration(value) * 24 * time.Hour, nil
	case "w", "week", "weeks":
		return time.Duration(value) * 7 * 24 * time.Hour, nil
	case "m", "month", "months":
		return time.Duration(value) * 30 * 24 * time.Hour, nil
	case "y", "year", "years":
		return time.Duration(value) * 365 * 24 * time.Hour, nil
	default:
		return 0, fmt.Errorf("unknown unit %q, use d/w/m/y", unit)
	}
}

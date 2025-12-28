package license

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const (
	// DefaultVault is the 1Password vault for Geal.AI secrets
	DefaultVault = "Geal.AI"

	// Item naming conventions
	MasterKeyItemTitle = "Geal.AI Master Key"
	LicenseItemPrefix  = "License: "
)

// OnePasswordClient wraps the 1Password CLI
type OnePasswordClient struct {
	vault string
}

// NewOnePasswordClient creates a client for the specified vault
func NewOnePasswordClient(vault string) *OnePasswordClient {
	if vault == "" {
		vault = DefaultVault
	}
	return &OnePasswordClient{vault: vault}
}

// IsAvailable checks if 1Password CLI is available and signed in
func (op *OnePasswordClient) IsAvailable() bool {
	cmd := exec.Command("op", "whoami", "--format=json")
	output, err := cmd.Output()
	if err != nil {
		return false
	}
	return len(output) > 0
}

// GetAccount returns the current 1Password account info
func (op *OnePasswordClient) GetAccount() (string, error) {
	cmd := exec.Command("op", "whoami", "--format=json")
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("not signed in to 1Password: %w", err)
	}

	var info struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(output, &info); err != nil {
		return "", err
	}

	return info.Email, nil
}

// EnsureVaultExists creates the vault if it doesn't exist
func (op *OnePasswordClient) EnsureVaultExists() error {
	// Check if vault exists
	cmd := exec.Command("op", "vault", "get", op.vault, "--format=json")
	if err := cmd.Run(); err == nil {
		return nil // Vault exists
	}

	// Create vault
	cmd = exec.Command("op", "vault", "create", op.vault,
		"--description", "Geal.AI license keys and secrets")
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("creating vault: %s: %w", string(output), err)
	}

	return nil
}

// StoreMasterKey saves the master key to 1Password
func (op *OnePasswordClient) StoreMasterKey(mk *MasterKey) error {
	keyB64 := base64.StdEncoding.EncodeToString(mk.Key)

	// Check if master key already exists
	existing, _ := op.GetMasterKey()
	if existing != nil {
		return fmt.Errorf("master key already exists (ID: %s), delete it first if you want to rotate", existing.ID)
	}

	// Create secure note with the master key
	cmd := exec.Command("op", "item", "create",
		"--category=Secure Note",
		"--vault", op.vault,
		"--title", MasterKeyItemTitle,
		fmt.Sprintf("notesPlain=%s", keyB64),
		fmt.Sprintf("KeyID[text]=%s", mk.ID),
		fmt.Sprintf("Created[text]=%s", mk.Created.Format(time.RFC3339)),
	)

	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("storing master key: %s: %w", string(output), err)
	}

	return nil
}

// GetMasterKey retrieves the master key from 1Password
func (op *OnePasswordClient) GetMasterKey() (*MasterKey, error) {
	cmd := exec.Command("op", "item", "get", MasterKeyItemTitle,
		"--vault", op.vault,
		"--format=json")

	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("master key not found in vault %q", op.vault)
	}

	var item struct {
		Fields []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
			Value string `json:"value"`
		} `json:"fields"`
	}

	if err := json.Unmarshal(output, &item); err != nil {
		return nil, fmt.Errorf("parsing response: %w", err)
	}

	mk := &MasterKey{}

	for _, field := range item.Fields {
		switch field.Label {
		case "notesPlain":
			mk.Key, err = base64.StdEncoding.DecodeString(field.Value)
			if err != nil {
				return nil, fmt.Errorf("decoding key: %w", err)
			}
		case "KeyID":
			mk.ID = field.Value
		case "Created":
			mk.Created, _ = time.Parse(time.RFC3339, field.Value)
		}
	}

	if len(mk.Key) == 0 {
		return nil, fmt.Errorf("master key data not found in item")
	}

	return mk, nil
}

// StoreLicense saves a license to 1Password
func (op *OnePasswordClient) StoreLicense(l *License, key LicenseKey) error {
	title := fmt.Sprintf("%s%s (%s)", LicenseItemPrefix, l.Customer, l.ID)

	cmd := exec.Command("op", "item", "create",
		"--category=Secure Note",
		"--vault", op.vault,
		"--title", title,
		fmt.Sprintf("notesPlain=%s", string(key)),
		fmt.Sprintf("LicenseID[text]=%s", l.ID),
		fmt.Sprintf("Customer[text]=%s", l.Customer),
		fmt.Sprintf("Email[text]=%s", l.Email),
		fmt.Sprintf("Products[text]=%s", strings.Join(l.Products, ", ")),
		fmt.Sprintf("IssuedAt[text]=%s", l.IssuedAt.Format(time.RFC3339)),
		fmt.Sprintf("ExpiresAt[text]=%s", l.ExpiresAt.Format(time.RFC3339)),
		fmt.Sprintf("MaxKBFiles[text]=%d", l.MaxKBFiles),
		fmt.Sprintf("MaxEntries[text]=%d", l.MaxEntries),
	)

	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("storing license: %s: %w", string(output), err)
	}

	return nil
}

// ListLicenses returns all licenses in the vault
func (op *OnePasswordClient) ListLicenses() ([]*LicenseSummary, error) {
	cmd := exec.Command("op", "item", "list",
		"--vault", op.vault,
		"--format=json")

	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("listing items: %w", err)
	}

	var items []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}

	if err := json.Unmarshal(output, &items); err != nil {
		return nil, fmt.Errorf("parsing response: %w", err)
	}

	var licenses []*LicenseSummary
	for _, item := range items {
		if strings.HasPrefix(item.Title, LicenseItemPrefix) {
			// Get full item details
			summary, err := op.getLicenseSummary(item.ID)
			if err != nil {
				continue
			}
			licenses = append(licenses, summary)
		}
	}

	return licenses, nil
}

// LicenseSummary is a brief view of a stored license
type LicenseSummary struct {
	ID         string
	Customer   string
	Email      string
	Products   []string
	ExpiresAt  time.Time
	LicenseKey LicenseKey
}

func (op *OnePasswordClient) getLicenseSummary(itemID string) (*LicenseSummary, error) {
	cmd := exec.Command("op", "item", "get", itemID,
		"--vault", op.vault,
		"--format=json")

	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	var item struct {
		Fields []struct {
			Label string `json:"label"`
			Value string `json:"value"`
		} `json:"fields"`
	}

	if err := json.Unmarshal(output, &item); err != nil {
		return nil, err
	}

	summary := &LicenseSummary{}

	for _, field := range item.Fields {
		switch field.Label {
		case "notesPlain":
			summary.LicenseKey = LicenseKey(field.Value)
		case "LicenseID":
			summary.ID = field.Value
		case "Customer":
			summary.Customer = field.Value
		case "Email":
			summary.Email = field.Value
		case "Products":
			summary.Products = strings.Split(field.Value, ", ")
		case "ExpiresAt":
			summary.ExpiresAt, _ = time.Parse(time.RFC3339, field.Value)
		}
	}

	return summary, nil
}

// GetLicenseByCustomer retrieves a license by customer name
func (op *OnePasswordClient) GetLicenseByCustomer(customer string) (*LicenseSummary, error) {
	licenses, err := op.ListLicenses()
	if err != nil {
		return nil, err
	}

	for _, l := range licenses {
		if strings.EqualFold(l.Customer, customer) {
			return l, nil
		}
	}

	return nil, fmt.Errorf("license for customer %q not found", customer)
}

package pipeline

import (
	"bytes"
	"embed"
	"fmt"
	"strings"
	"text/template"

	"hpe-specs/pkg/models"
)

// PromptBuilder builds prompts for LLM interactions
type PromptBuilder struct {
	templates map[string]*template.Template
}

// NewPromptBuilder creates a new prompt builder
func NewPromptBuilder(promptsFS embed.FS) (*PromptBuilder, error) {
	pb := &PromptBuilder{
		templates: make(map[string]*template.Template),
	}

	// Load templates from embedded filesystem
	templateFiles := []string{
		"prompts/analysis.tmpl",
		"prompts/synthesis.tmpl",
		"prompts/clarification.tmpl",
	}

	for _, file := range templateFiles {
		content, err := promptsFS.ReadFile(file)
		if err != nil {
			// Use default templates if files not found
			continue
		}

		name := strings.TrimSuffix(strings.TrimPrefix(file, "prompts/"), ".tmpl")
		tmpl, err := template.New(name).Parse(string(content))
		if err != nil {
			return nil, fmt.Errorf("parsing template %s: %w", file, err)
		}
		pb.templates[name] = tmpl
	}

	// Add default templates if not loaded
	if _, ok := pb.templates["synthesis"]; !ok {
		pb.templates["synthesis"] = template.Must(template.New("synthesis").Parse(defaultSynthesisTemplate))
	}
	if _, ok := pb.templates["analysis"]; !ok {
		pb.templates["analysis"] = template.Must(template.New("analysis").Parse(defaultAnalysisTemplate))
	}
	if _, ok := pb.templates["clarification"]; !ok {
		pb.templates["clarification"] = template.Must(template.New("clarification").Parse(defaultClarificationTemplate))
	}

	return pb, nil
}

// SynthesisData holds data for synthesis prompt
type SynthesisData struct {
	Question string
	Intent   string
	Context  string
	Models   []string
}

// BuildSynthesisPrompt builds a prompt for answer synthesis
func (pb *PromptBuilder) BuildSynthesisPrompt(question string, intent models.Intent, sections []*ScoredSection) string {
	// Build context from sections
	var contextBuilder strings.Builder

	for i, s := range sections {
		if i > 0 {
			contextBuilder.WriteString("\n---\n\n")
		}

		// Add section path for context
		contextBuilder.WriteString(fmt.Sprintf("## %s\n", strings.Join(s.Section.Path, " > ")))
		contextBuilder.WriteString(fmt.Sprintf("*Source: %s*\n\n", s.Section.DocumentID))

		// Add content
		contextBuilder.WriteString(s.Section.Content)
		contextBuilder.WriteString("\n")
	}

	data := SynthesisData{
		Question: question,
		Intent:   string(intent),
		Context:  contextBuilder.String(),
	}

	var buf bytes.Buffer
	if err := pb.templates["synthesis"].Execute(&buf, data); err != nil {
		// Fallback to simple prompt
		return fmt.Sprintf("Based on this documentation:\n\n%s\n\nAnswer this question: %s", data.Context, question)
	}

	return buf.String()
}

// AnalysisData holds data for analysis prompt
type AnalysisData struct {
	Question string
	Models   string
}

// BuildAnalysisPrompt builds a prompt for query analysis
func (pb *PromptBuilder) BuildAnalysisPrompt(question string, availableModels []string) string {
	data := AnalysisData{
		Question: question,
		Models:   strings.Join(availableModels, ", "),
	}

	var buf bytes.Buffer
	if err := pb.templates["analysis"].Execute(&buf, data); err != nil {
		return fmt.Sprintf("Analyze this question about HPE servers: %s", question)
	}

	return buf.String()
}

// ClarificationData holds data for clarification prompt
type ClarificationData struct {
	Question string
	Reason   string
}

// BuildClarificationPrompt builds a prompt for generating clarifying questions
func (pb *PromptBuilder) BuildClarificationPrompt(question, reason string) string {
	data := ClarificationData{
		Question: question,
		Reason:   reason,
	}

	var buf bytes.Buffer
	if err := pb.templates["clarification"].Execute(&buf, data); err != nil {
		return fmt.Sprintf("The question '%s' is ambiguous. Please ask a clarifying question.", question)
	}

	return buf.String()
}

// Default templates
const defaultSynthesisTemplate = `DOCUMENTATION:
{{.Context}}

---

QUESTION: {{.Question}}

{{if eq .Intent "compare"}}
TASK: This is a COMPARISON question. You must:
1. Identify ALL models/items being compared (e.g., DL345 vs DL380)
2. Focus on the specific attribute being compared (e.g., memory, processors)
3. Create a clear comparison table with the key differences
4. Highlight the most significant differences
5. Do NOT include unrelated information (boot options, drive cages, etc.)
{{else if eq .Intent "configure"}}
TASK: Focus on configuration rules, dependencies, requirements, or incompatibilities.
Reference specific rule IDs when applicable.
{{else if eq .Intent "recommend"}}
TASK: Provide a recommendation based on the requirements mentioned.
Justify your recommendation with specific specifications.
{{else if eq .Intent "list"}}
TASK: Provide a comprehensive list of available options with their key specifications.
{{else if eq .Intent "explain"}}
TASK: Provide a clear technical explanation of the concept or feature.
{{else}}
TASK: Answer the question directly and concisely.
{{end}}

RULES:
1. Answer EXACTLY what was asked - do not include unrelated information
2. Base your answer ONLY on the documentation above
3. If comparing models, ensure you cover ALL models mentioned in the question
4. If information is missing, explicitly state what's not available
5. Use markdown tables for comparisons and lists of specs
6. Be concise - don't pad the answer with generic information

ANSWER:`

const defaultAnalysisTemplate = `Analyze this question about HPE ProLiant servers.

Available server models: {{.Models}}

Question: "{{.Question}}"

Extract the following as JSON:
{
  "target_models": ["list of server models mentioned or implied"],
  "categories": ["processor", "memory", "storage", "networking", "gpu", "power", "cooling", "configuration"],
  "intent": "lookup|compare|configure|recommend|list|explain",
  "entities": [{"type": "sku|capacity|speed|model|cores|wattage", "value": "...", "unit": "..."}],
  "clarification": null or "question to ask if the query is ambiguous"
}

Respond with JSON only:`

const defaultClarificationTemplate = `The user asked: "{{.Question}}"

This question is ambiguous because: {{.Reason}}

Generate a polite clarifying question that will help understand exactly what the user needs.
Be specific about what information would help answer their question.

Clarifying question:`

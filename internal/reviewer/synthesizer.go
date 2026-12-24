package reviewer

import (
	"context"
	"fmt"
	"strings"

	"github.com/yourusername/sg-playbook-reviewer/internal/elefant"
	"github.com/yourusername/sg-playbook-reviewer/internal/playbook"
)

type synthesizedPlaybookOutput struct {
	Rules []playbook.Rule `json:"rules"`
}

var synthesizeRulesSchema = []byte(`{
  "type": "object",
  "properties": {
    "rules": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "id": { "type": "string" },
          "category": { "type": "string" },
          "title": { "type": "string" },
          "target_position": { "type": "string" },
          "unacceptable_triggers": { "type": "string" },
          "statute_reference": { "type": "string" },
          "severity": { "type": "string", "enum": ["HIGH", "MEDIUM", "LOW"] }
        },
        "required": ["id", "category", "title", "target_position", "unacceptable_triggers", "statute_reference", "severity"]
      }
    }
  },
  "required": ["rules"]
}`)

// SynthesizeRules uses local Ollama structured output to turn a Singapore legal topic
// and live Elefant statutory/case authorities into clean, toggleable playbook rules.
// No client contract text is ever used or transmitted.
func (e *Engine) SynthesizeRules(ctx context.Context, topic string, authorities []elefant.Authority) ([]playbook.Rule, error) {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return nil, fmt.Errorf("topic is required to synthesize rules")
	}

	var authBuilder strings.Builder
	if len(authorities) > 0 {
		limit := len(authorities)
		if limit > 8 {
			limit = 8
		}
		authBuilder.WriteString("RETRIEVED SINGAPORE LEGAL AUTHORITIES (from Elefant Legal):\n")
		for i := 0; i < limit; i++ {
			a := authorities[i]
			authBuilder.WriteString(fmt.Sprintf(
				"%d. [%s] %s (%s)\n   URL: %s\n   Excerpt: %s\n",
				i+1, a.Collection, a.Title, a.Date, a.URL, a.Snippet,
			))
		}
	} else {
		authBuilder.WriteString("No live authorities retrieved (offline mode); use accurate Singapore statutory and common-law principles.\n")
	}

	systemPrompt := "You are a Singapore LegalTech playbook architect. Synthesize 4 to 6 practical, crisp contract review rules for the requested Singapore legal topic. Ground statute_reference directly in the retrieved Singapore statutes or cases when provided. Keep target_position and unacceptable_triggers concise (1-2 sentences each) and actionable for automated contract review."
	userPrompt := fmt.Sprintf(
		"REGULATION / LEGAL TOPIC: %s\n\n%s\nGenerate 4 to 6 structured playbook rules with IDs like SG-DYN-01, SG-DYN-02, etc.",
		topic,
		authBuilder.String(),
	)

	var out synthesizedPlaybookOutput
	if err := e.Client.GenerateStructured(ctx, systemPrompt, userPrompt, synthesizeRulesSchema, &out); err != nil {
		return nil, fmt.Errorf("ollama rule synthesis failed: %w", err)
	}
	if len(out.Rules) == 0 {
		return nil, fmt.Errorf("model returned no playbook rules for %q", topic)
	}

	// Normalize IDs, enable all synthesized rules by default, and validate severities
	cleaned := make([]playbook.Rule, 0, len(out.Rules))
	for idx, r := range out.Rules {
		r.ID = strings.TrimSpace(r.ID)
		if r.ID == "" {
			r.ID = fmt.Sprintf("SG-DYN-%02d", idx+1)
		}
		r.Category = strings.TrimSpace(r.Category)
		if r.Category == "" {
			r.Category = "Singapore Law"
		}
		r.Title = strings.TrimSpace(r.Title)
		r.TargetPosition = strings.TrimSpace(r.TargetPosition)
		r.UnacceptableTriggers = strings.TrimSpace(r.UnacceptableTriggers)
		r.StatuteReference = strings.TrimSpace(r.StatuteReference)
		r.Enabled = true

		switch strings.ToUpper(string(r.Severity)) {
		case "HIGH":
			r.Severity = playbook.SeverityHigh
		case "LOW":
			r.Severity = playbook.SeverityLow
		default:
			r.Severity = playbook.SeverityMedium
		}
		if r.Title != "" && r.TargetPosition != "" {
			cleaned = append(cleaned, r)
		}
	}
	if len(cleaned) == 0 {
		return nil, fmt.Errorf("synthesized rules were empty after validation")
	}
	return cleaned, nil
}

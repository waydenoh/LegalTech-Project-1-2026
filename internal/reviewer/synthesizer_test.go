package reviewer_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yourusername/sg-playbook-reviewer/internal/elefant"
	"github.com/yourusername/sg-playbook-reviewer/internal/llm"
	"github.com/yourusername/sg-playbook-reviewer/internal/playbook"
	"github.com/yourusername/sg-playbook-reviewer/internal/reviewer"
)

func TestSynthesizeRules_WithMockOllamaAndElefantAuthorities(t *testing.T) {
	var promptReceived string

	mockOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			t.Errorf("unexpected ollama path: %s", r.URL.Path)
		}
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode ollama request: %v", err)
		}
		for _, m := range req.Messages {
			if m.Role == "user" {
				promptReceived = m.Content
			}
		}

		structuredJSON := `{
			"rules": [
				{
					"id": "SG-DYN-01",
					"category": "Termination Notice",
					"title": "Mutual Statutory Termination Notice",
					"target_position": "Both parties must have equal termination notice periods meeting Employment Act s. 10 minimums.",
					"unacceptable_triggers": "Asymmetric notice periods disadvantaging the employee.",
					"statute_reference": "Employment Act 1968, s. 10",
					"severity": "HIGH"
				},
				{
					"id": "",
					"category": "",
					"title": "Salary Payment Timing",
					"target_position": "Salary must be paid within 7 days after the end of the salary period.",
					"unacceptable_triggers": "Withholding salary indefinitely without statutory basis.",
					"statute_reference": "Employment Act 1968, s. 21",
					"severity": "MEDIUM"
				}
			]
		}`

		respEnvelope := map[string]any{
			"message": map[string]string{
				"role":    "assistant",
				"content": structuredJSON,
			},
			"done_reason": "stop",
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(respEnvelope)
	}))
	defer mockOllama.Close()

	client := llm.NewOllamaClient(mockOllama.URL, "qwen3.5:4b")
	eng := reviewer.NewEngine(client, 2)

	authorities := []elefant.Authority{
		{
			Collection:  "sg.legislation",
			Kind:        "legislation",
			Title:       "Employment Act 1968",
			URL:         "https://sso.agc.gov.sg/Act/EmA1968",
			Date:        "2024-01-01",
			Snippet:     "Notice of termination of contract of service shall be the same for both employer and employee.",
			IsSingapore: true,
		},
	}

	rules, err := eng.SynthesizeRules(context.Background(), "Employment Act 1968", authorities)
	if err != nil {
		t.Fatalf("SynthesizeRules failed: %v", err)
	}
	if !strings.Contains(promptReceived, "Employment Act 1968") || !strings.Contains(promptReceived, "sso.agc.gov.sg") {
		t.Errorf("expected retrieved authority context in Ollama prompt, got: %s", promptReceived)
	}
	if len(rules) != 2 {
		t.Fatalf("expected 2 synthesized rules, got %d", len(rules))
	}
	if !rules[0].Enabled || rules[0].Severity != playbook.SeverityHigh {
		t.Errorf("unexpected rule[0]: %+v", rules[0])
	}
	if rules[1].ID != "SG-DYN-02" || rules[1].Category != "Singapore Law" {
		t.Errorf("expected fallback ID and category normalization on rule[1], got %+v", rules[1])
	}
}

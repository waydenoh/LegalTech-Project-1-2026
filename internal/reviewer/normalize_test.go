package reviewer_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yourusername/sg-playbook-reviewer/internal/llm"
	"github.com/yourusername/sg-playbook-reviewer/internal/playbook"
	"github.com/yourusername/sg-playbook-reviewer/internal/reviewer"
)

func TestMatchContractSpan_SmartQuotesDashesAndNewlines(t *testing.T) {
	contract := "2. DEPOSIT\nThe Landlord\u2019s \u201Csole discretion\u201D applies for a\n1\u2013month\u00A0stay \u2014 no refund."

	// LLM returns straight quotes, ASCII hyphens, and single spaces
	llmQuote := `Landlord's "sole discretion" applies for a 1-month stay - no refund.`

	start, end, verbatim, ok := reviewer.MatchContractSpan(contract, llmQuote)
	if !ok {
		t.Fatalf("expected normalized match for smart quotes/dashes/newlines")
	}
	if contract[start:end] != verbatim {
		t.Fatalf("byte span mismatch: contract[%d:%d]=%q vs verbatim=%q", start, end, contract[start:end], verbatim)
	}
	if !strings.Contains(verbatim, "\u201Csole discretion\u201D") {
		t.Errorf("expected verbatim substring to preserve original smart quotes, got %q", verbatim)
	}
}

func TestReviewContractWithProgress_SnapsVerbatimQuoteAndEmitsStages(t *testing.T) {
	var callNum atomic.Int32
	mockOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := callNum.Add(1)
		var content string
		if n == 1 {
			// Pass 1: return straight-quote version of smart-quoted contract text
			content = `{
				"findings": [
					{
						"rule_id": "SG-TA-04",
						"rule_title": "Security Deposit",
						"status": "flagged",
						"severity": "high",
						"exact_quote": "Landlord's \"sole discretion\" to forfeit",
						"statute_reference": "CEA Guidelines",
						"plain_explanation": "Allows arbitrary forfeiture."
					}
				]
			}`
		} else {
			// Pass 2: redline
			content = `{
				"proposed_clause": "Deposit shall be refunded within 14 days.",
				"negotiation_note": "Standard CEA practice.",
				"action_type": "REPLACE"
			}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message":     map[string]string{"role": "assistant", "content": content},
			"done_reason": "stop",
		})
	}))
	defer mockOllama.Close()

	contract := "The Landlord\u2019s \u201Csole discretion\u201D to forfeit the deposit is unfair."
	pb := playbook.Playbook{
		Name:         "Test Playbook",
		Jurisdiction: "Singapore",
		Rules: []playbook.Rule{
			{ID: "SG-TA-04", Title: "Security Deposit", Enabled: true, Severity: playbook.SeverityHigh},
		},
	}

	eng := reviewer.NewEngine(llm.NewOllamaClient(mockOllama.URL, "qwen3.5:4b"), 2)
	var stages []string
	report, err := eng.ReviewContractWithProgress(context.Background(), pb, contract, true, func(p reviewer.ReviewProgress) {
		stages = append(stages, p.Stage)
	})
	if err != nil {
		t.Fatalf("ReviewContractWithProgress failed: %v", err)
	}
	if len(report.Findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(report.Findings))
	}
	f := report.Findings[0]
	if !f.QuoteVerified {
		t.Errorf("expected QuoteVerified=true via normalized matching")
	}
	if f.ExactQuote != "Landlord\u2019s \u201Csole discretion\u201D to forfeit" {
		t.Errorf("expected ExactQuote to snap to verbatim smart-quoted substring, got %q", f.ExactQuote)
	}
	if f.Status != "FLAGGED" || f.Severity != playbook.SeverityHigh {
		t.Errorf("expected normalized FLAGGED/HIGH, got %s/%s", f.Status, f.Severity)
	}
	if f.Redline == nil || f.Redline.ActionType != "REPLACE" {
		t.Errorf("expected Pass 2 REPLACE redline, got %+v", f.Redline)
	}

	joined := strings.Join(stages, ",")
	if !strings.Contains(joined, "pass1_audit") || !strings.Contains(joined, "pass2_redlines") || !strings.Contains(joined, "done") {
		t.Errorf("expected pass1_audit -> pass2_redlines -> done stages, got: %s", joined)
	}
}

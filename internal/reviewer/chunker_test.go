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

func TestChunkContract_SplitsLongContractAlongSections(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 12; i++ {
		b.WriteString("1. SECTION CLAUSE\n")
		b.WriteString(strings.Repeat("The Landlord and Tenant agree to comply with Singapore residential tenancy obligations. ", 25))
		b.WriteString("\n\n")
	}
	longContract := b.String()

	chunks := reviewer.ChunkContract(longContract, 4000)
	if len(chunks) < 3 {
		t.Fatalf("expected long contract (%d chars) to split into >= 3 chunks, got %d", len(longContract), len(chunks))
	}
	for i, c := range chunks {
		if len(c) > 4200 {
			t.Errorf("chunk %d exceeded max size: %d chars", i, len(c))
		}
	}
	if est := reviewer.EstimateTokens(longContract); est < 1000 {
		t.Errorf("expected EstimateTokens >= 1000, got %d", est)
	}
}

func TestMergeChunkFindings_FlaggedBeatsPassBeatsMissing(t *testing.T) {
	rules := []playbook.Rule{
		{ID: "SG-TA-01", Title: "Stamp Duty", Enabled: true, Severity: playbook.SeverityHigh},
		{ID: "SG-TA-02", Title: "Minimum Stay", Enabled: true, Severity: playbook.SeverityHigh},
		{ID: "SG-TA-07", Title: "PDPA", Enabled: true, Severity: playbook.SeverityLow},
	}

	chunk1 := []playbook.AuditFinding{
		// Clause 1 doesn't mention Stamp Duty yet -> MISSING_CLAUSE
		{RuleID: "SG-TA-01", Status: "MISSING_CLAUSE", Severity: playbook.SeverityHigh},
		// Clause 1 violates Minimum Stay -> FLAGGED
		{RuleID: "SG-TA-02", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "1 month", QuoteVerified: true},
		{RuleID: "SG-TA-07", Status: "MISSING_CLAUSE", Severity: playbook.SeverityLow},
	}
	chunk2 := []playbook.AuditFinding{
		// Clause 8 contains valid Stamp Duty -> PASS (must override chunk1's MISSING_CLAUSE!)
		{RuleID: "SG-TA-01", Status: "PASS", Severity: playbook.SeverityHigh},
		// Clause 8 doesn't mention stay -> MISSING_CLAUSE (chunk1's FLAGGED must win!)
		{RuleID: "SG-TA-02", Status: "MISSING_CLAUSE", Severity: playbook.SeverityHigh},
		// Still missing in chunk2 -> stays MISSING_CLAUSE
		{RuleID: "SG-TA-07", Status: "MISSING_CLAUSE", Severity: playbook.SeverityLow},
	}

	merged := reviewer.MergeChunkFindings(rules, [][]playbook.AuditFinding{chunk1, chunk2})
	byID := make(map[string]playbook.AuditFinding)
	for _, f := range merged {
		byID[f.RuleID] = f
	}

	if byID["SG-TA-01"].Status != "PASS" {
		t.Errorf("expected SG-TA-01 PASS (present in chunk 2), got %s", byID["SG-TA-01"].Status)
	}
	if byID["SG-TA-02"].Status != "FLAGGED" {
		t.Errorf("expected SG-TA-02 FLAGGED (violated in chunk 1), got %s", byID["SG-TA-02"].Status)
	}
	if byID["SG-TA-07"].Status != "MISSING_CLAUSE" {
		t.Errorf("expected SG-TA-07 MISSING_CLAUSE (absent in all chunks), got %s", byID["SG-TA-07"].Status)
	}
}

func TestReviewContractWithOptions_ChunkingAndPartyStanceInjection(t *testing.T) {
	var calls atomic.Int32
	var sawStance atomic.Bool

	mockOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "Landlord") {
				sawStance.Store(true)
			}
		}

		content := `{"findings":[{"rule_id":"SG-TA-01","rule_title":"Stamp Duty","status":"PASS","severity":"HIGH","exact_quote":"","statute_reference":"SDA 1929","plain_explanation":"Compliant."}]}`
		if n == 1 {
			content = `{"findings":[{"rule_id":"SG-TA-01","rule_title":"Stamp Duty","status":"MISSING_CLAUSE","severity":"HIGH","exact_quote":"","statute_reference":"SDA 1929","plain_explanation":"Not in section 1."}]}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message":     map[string]string{"role": "assistant", "content": content},
			"done_reason": "stop",
		})
	}))
	defer mockOllama.Close()

	contract := "1. PREMISES\n" + strings.Repeat("Lease clauses. ", 40) + "\n\n2. STAMP DUTY\nTenant pays IRAS stamp duty within 14 days."
	pb := playbook.Playbook{
		Name:         "Tenancy",
		Jurisdiction: "Singapore",
		Rules:        []playbook.Rule{{ID: "SG-TA-01", Title: "Stamp Duty", Enabled: true, Severity: playbook.SeverityHigh}},
	}

	eng := reviewer.NewEngine(llm.NewOllamaClient(mockOllama.URL, "qwen3.5:4b"), 2)
	rep, err := eng.ReviewContractWithOptions(context.Background(), pb, contract, reviewer.ReviewOptions{
		GenerateRedlines: false,
		PartyStance:      "Landlord",
		MaxChunkChars:    350, // force 2+ chunks
	})
	if err != nil {
		t.Fatalf("chunked review failed: %v", err)
	}
	if rep.ChunkCount < 2 {
		t.Errorf("expected ChunkCount >= 2, got %d", rep.ChunkCount)
	}
	if rep.PartyStance != "Landlord" {
		t.Errorf("expected PartyStance=Landlord, got %q", rep.PartyStance)
	}
	if !sawStance.Load() {
		t.Errorf("expected party stance to be injected into Ollama system prompt")
	}
	if rep.MissingCount != 0 || rep.FlaggedCount != 0 {
		t.Errorf("expected chunk 2 PASS to override chunk 1 MISSING_CLAUSE, got flagged=%d missing=%d", rep.FlaggedCount, rep.MissingCount)
	}
}

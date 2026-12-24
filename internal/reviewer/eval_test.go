package reviewer_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yourusername/sg-playbook-reviewer/internal/llm"
	"github.com/yourusername/sg-playbook-reviewer/internal/playbook"
	"github.com/yourusername/sg-playbook-reviewer/internal/reviewer"
)

type evalFixture struct {
	name             string
	presetID         string
	contract         string
	expectedIssueIDs []string
}

// TestSyntheticAccuracyEvalHarness measures catch rate and quote-verification rate across
// synthetic Singapore legal fixtures (runs offline with deterministic mock responses by default;
// set LIVE_OLLAMA_EVAL=1 to benchmark against your local Ollama daemon).
func TestSyntheticAccuracyEvalHarness(t *testing.T) {
	presets, err := playbook.PresetPlaybooks()
	if err != nil {
		t.Fatalf("load presets: %v", err)
	}
	presetByID := make(map[string]playbook.Preset, len(presets))
	for _, p := range presets {
		presetByID[p.ID] = p
	}

	fixtures := []evalFixture{
		{
			name:             "SG Tenancy Traps (Smart Quotes + Lockout + California Law)",
			presetID:         "sg-tenancy",
			contract:         presetByID["sg-tenancy"].Samples[0].Text,
			expectedIssueIDs: []string{"SG-TA-01", "SG-TA-02", "SG-TA-03", "SG-TA-04", "SG-TA-05", "SG-TA-07", "SG-TA-08"},
		},
		{
			name:             "SG Employment Act Traps (Asymmetric Notice + Worldwide Non-Compete)",
			presetID:         "sg-employment",
			contract:         presetByID["sg-employment"].Samples[0].Text,
			expectedIssueIDs: []string{"SG-EMP-02", "SG-EMP-03", "SG-EMP-04", "SG-EMP-05", "SG-EMP-06"},
		},
		{
			name:             "SG PDPA DPA Traps (NRIC Retention + Resale + Overseas Transfer)",
			presetID:         "sg-pdpa",
			contract:         presetByID["sg-pdpa"].Samples[0].Text,
			expectedIssueIDs: []string{"SG-PDPA-01", "SG-PDPA-02", "SG-PDPA-03", "SG-PDPA-04", "SG-PDPA-05", "SG-PDPA-06"},
		},
		{
			name:             "SG Commercial NDA Traps (Perpetual + No Carve-Outs + Delaware Law)",
			presetID:         "sg-nda",
			contract:         presetByID["sg-nda"].Samples[0].Text,
			expectedIssueIDs: []string{"SG-NDA-01", "SG-NDA-02", "SG-NDA-03", "SG-NDA-04", "SG-NDA-06"},
		},
	}

	liveMode := os.Getenv("LIVE_OLLAMA_EVAL") == "1"
	var client *llm.OllamaClient

	if liveMode {
		ollamaURL := os.Getenv("OLLAMA_URL")
		model := os.Getenv("OLLAMA_MODEL")
		client = llm.NewOllamaClient(ollamaURL, model)
		t.Logf("Running LIVE Ollama accuracy eval against %s (%s)", client.BaseURL, client.Model)
	} else {
		mockSrv := newEvalMockOllama(t)
		defer mockSrv.Close()
		client = llm.NewOllamaClient(mockSrv.URL, "mock-eval-model")
	}

	eng := reviewer.NewEngine(client, 2)

	totalExpected := 0
	totalCaught := 0
	totalQuoted := 0
	totalVerified := 0

	for _, fx := range fixtures {
		preset := presetByID[fx.presetID]
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		rep, err := eng.ReviewContractWithOptions(ctx, preset.Playbook, fx.contract, reviewer.ReviewOptions{
			GenerateRedlines: false,
			PartyStance:      preset.DefaultStance,
		})
		cancel()
		if err != nil {
			t.Fatalf("[%s] review failed: %v", fx.name, err)
		}

		statusByRule := make(map[string]playbook.AuditFinding, len(rep.Findings))
		for _, f := range rep.Findings {
			statusByRule[f.RuleID] = f
			if f.ExactQuote != "" {
				totalQuoted++
				if f.QuoteVerified {
					totalVerified++
				}
			}
		}

		caught := 0
		for _, expID := range fx.expectedIssueIDs {
			totalExpected++
			if f, ok := statusByRule[expID]; ok && (f.Status == "FLAGGED" || f.Status == "MISSING_CLAUSE") {
				caught++
				totalCaught++
			}
		}
		t.Logf("[%s] Catch rate: %d/%d", fx.name, caught, len(fx.expectedIssueIDs))
	}

	catchRate := float64(totalCaught) / float64(totalExpected) * 100
	quoteVerifyRate := 100.0
	if totalQuoted > 0 {
		quoteVerifyRate = float64(totalVerified) / float64(totalQuoted) * 100
	}
	t.Logf("OVERALL EVAL METRICS -> Catch Rate: %.1f%% (%d/%d) | Quote Verification Rate: %.1f%% (%d/%d)",
		catchRate, totalCaught, totalExpected, quoteVerifyRate, totalVerified, totalQuoted)

	minCatch := 80.0
	if !liveMode {
		minCatch = 100.0
	}
	if catchRate < minCatch {
		t.Errorf("catch rate %.1f%% fell below threshold %.1f%%", catchRate, minCatch)
	}
	if quoteVerifyRate < 90.0 {
		t.Errorf("quote verification rate %.1f%% fell below threshold 90.0%%", quoteVerifyRate)
	}
}

func newEvalMockOllama(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := ""
		for _, m := range req.Messages {
			if m.Role == "user" {
				prompt = m.Content
			}
		}

		var findings []playbook.AuditFinding
		switch {
		case strings.Contains(prompt, "SG-TA-01"):
			findings = []playbook.AuditFinding{
				{RuleID: "SG-TA-01", RuleTitle: "Stamp Duty", Status: "MISSING_CLAUSE", Severity: playbook.SeverityHigh},
				{RuleID: "SG-TA-02", RuleTitle: "Minimum Stay", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "fixed term of one (1) month"},
				{RuleID: "SG-TA-03", RuleTitle: "Lockout", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "change all door locks, disconnect electricity and water supplies"},
				{RuleID: "SG-TA-04", RuleTitle: "Deposit", Status: "FLAGGED", Severity: playbook.SeverityMedium, ExactQuote: "forfeit the entire security deposit at its sole discretion"},
				{RuleID: "SG-TA-05", RuleTitle: "Repairs", Status: "FLAGGED", Severity: playbook.SeverityMedium, ExactQuote: "replacement of the air-conditioning compressor"},
				{RuleID: "SG-TA-07", RuleTitle: "PDPA", Status: "FLAGGED", Severity: playbook.SeverityLow, ExactQuote: "sharing and selling the Tenant's NRIC/FIN details"},
				{RuleID: "SG-TA-08", RuleTitle: "Governing Law", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "laws of the State of California, USA"},
			}
		case strings.Contains(prompt, "SG-EMP-02"):
			findings = []playbook.AuditFinding{
				{RuleID: "SG-EMP-02", RuleTitle: "Salary", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "withhold final salary at its discretion"},
				{RuleID: "SG-EMP-03", RuleTitle: "Notice", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "three (3) days' notice or by summary dismissal"},
				{RuleID: "SG-EMP-04", RuleTitle: "Non-Compete", Status: "FLAGGED", Severity: playbook.SeverityMedium, ExactQuote: "period of five (5) years following termination"},
				{RuleID: "SG-EMP-05", RuleTitle: "Leave & CPF", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "Company shall not make CPF contributions"},
				{RuleID: "SG-EMP-06", RuleTitle: "Employee Data", Status: "FLAGGED", Severity: playbook.SeverityLow, ExactQuote: "share and monetize the Employee's NRIC number"},
			}
		case strings.Contains(prompt, "SG-PDPA-01"):
			findings = []playbook.AuditFinding{
				{RuleID: "SG-PDPA-01", RuleTitle: "Consent", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "reuse, profile, and sell all personal data"},
				{RuleID: "SG-PDPA-02", RuleTitle: "NRIC", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "upload full photocopies of their Singapore NRIC"},
				{RuleID: "SG-PDPA-03", RuleTitle: "Security", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "disclaims all responsibility for implementing technical or organisational security safeguards"},
				{RuleID: "SG-PDPA-04", RuleTitle: "Breach", Status: "MISSING_CLAUSE", Severity: playbook.SeverityHigh},
				{RuleID: "SG-PDPA-05", RuleTitle: "Transfer", Status: "FLAGGED", Severity: playbook.SeverityMedium, ExactQuote: "freely transfer personal data to any affiliate or sub-processor"},
				{RuleID: "SG-PDPA-06", RuleTitle: "Access", Status: "FLAGGED", Severity: playbook.SeverityMedium, ExactQuote: "charge S$2,500 per request"},
			}
		case strings.Contains(prompt, "SG-NDA-01"):
			findings = []playbook.AuditFinding{
				{RuleID: "SG-NDA-01", RuleTitle: "Exclusions", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "with no exclusions whatsoever"},
				{RuleID: "SG-NDA-02", RuleTitle: "Purpose", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "strictly prohibited from disclosing Confidential Information to its own external legal counsel"},
				{RuleID: "SG-NDA-03", RuleTitle: "Duration", Status: "FLAGGED", Severity: playbook.SeverityMedium, ExactQuote: "survive in perpetuity forever"},
				{RuleID: "SG-NDA-04", RuleTitle: "Compelled", Status: "FLAGGED", Severity: playbook.SeverityMedium, ExactQuote: "constitute an automatic material breach"},
				{RuleID: "SG-NDA-06", RuleTitle: "Governing Law", Status: "FLAGGED", Severity: playbook.SeverityHigh, ExactQuote: "laws of the State of Delaware, USA"},
			}
		}

		contentBytes, _ := json.Marshal(map[string]any{"findings": findings})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message":     map[string]string{"role": "assistant", "content": string(contentBytes)},
			"done_reason": "stop",
		})
	}))
}

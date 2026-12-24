package reviewer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/yourusername/sg-playbook-reviewer/internal/llm"
	"github.com/yourusername/sg-playbook-reviewer/internal/playbook"
)

// ReviewProgress reports live execution stage during two-pass inference.
type ReviewProgress struct {
	Stage       string `json:"stage"` // "idle", "pass1_audit", "pass2_redlines", "done", "error"
	Message     string `json:"message"`
	Completed   int    `json:"completed"`
	Total       int    `json:"total"`
	Chunk       int    `json:"chunk,omitempty"`
	TotalChunks int    `json:"total_chunks,omitempty"`
	ActiveRule  string `json:"active_rule,omitempty"`
}

// ProgressCallback receives live progress updates during ReviewContract.
type ProgressCallback func(ReviewProgress)

// ReviewOptions configures a contract review run.
type ReviewOptions struct {
	GenerateRedlines bool
	PartyStance      string
	MaxChunkChars    int
	OnProgress       ProgressCallback
}

type Engine struct {
	Client      *llm.OllamaClient
	Concurrency int
}

func NewEngine(client *llm.OllamaClient, concurrency int) *Engine {
	if concurrency <= 0 {
		concurrency = 2
	}
	return &Engine{
		Client:      client,
		Concurrency: concurrency,
	}
}

type auditPassOutput struct {
	Findings []playbook.AuditFinding `json:"findings"`
}

var auditSchema = []byte(`{
  "type": "object",
  "properties": {
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "rule_id": { "type": "string" },
          "rule_title": { "type": "string" },
          "status": { "type": "string", "enum": ["PASS", "FLAGGED", "MISSING_CLAUSE"] },
          "severity": { "type": "string", "enum": ["HIGH", "MEDIUM", "LOW"] },
          "exact_quote": { "type": "string" },
          "statute_reference": { "type": "string" },
          "plain_explanation": { "type": "string" }
        },
        "required": ["rule_id", "rule_title", "status", "severity", "exact_quote", "statute_reference", "plain_explanation"]
      }
    }
  },
  "required": ["findings"]
}`)

var redlineSchema = []byte(`{
  "type": "object",
  "properties": {
    "proposed_clause": { "type": "string" },
    "negotiation_note": { "type": "string" },
    "action_type": { "type": "string", "enum": ["REPLACE", "INSERT"] }
  },
  "required": ["proposed_clause", "negotiation_note", "action_type"]
}`)

// ReviewContract runs two-pass contract auditing and optional concurrent redline drafting.
func (e *Engine) ReviewContract(ctx context.Context, pb playbook.Playbook, contractText string, generateRedlines bool) (*playbook.AuditReport, error) {
	return e.ReviewContractWithOptions(ctx, pb, contractText, ReviewOptions{
		GenerateRedlines: generateRedlines,
	})
}

// ReviewContractWithProgress runs two-pass auditing while emitting live progress updates.
func (e *Engine) ReviewContractWithProgress(
	ctx context.Context,
	pb playbook.Playbook,
	contractText string,
	generateRedlines bool,
	onProgress ProgressCallback,
) (*playbook.AuditReport, error) {
	return e.ReviewContractWithOptions(ctx, pb, contractText, ReviewOptions{
		GenerateRedlines: generateRedlines,
		OnProgress:       onProgress,
	})
}

// ReviewContractWithOptions executes section-chunked Pass 1 auditing (with party stance & quote verification)
// and concurrent Pass 2 redline drafting, respecting context cancellation throughout.
func (e *Engine) ReviewContractWithOptions(
	ctx context.Context,
	pb playbook.Playbook,
	contractText string,
	opts ReviewOptions,
) (*playbook.AuditReport, error) {
	emit := func(p ReviewProgress) {
		if opts.OnProgress != nil {
			opts.OnProgress(p)
		}
	}

	activeRules := make([]playbook.Rule, 0, len(pb.Rules))
	for _, r := range pb.Rules {
		if r.Enabled {
			activeRules = append(activeRules, r)
		}
	}
	if len(activeRules) == 0 {
		return nil, fmt.Errorf("no active playbook rules enabled; enable at least one rule before running a review")
	}

	rulesJSON, err := json.MarshalIndent(activeRules, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal active rules: %w", err)
	}

	stance := strings.TrimSpace(opts.PartyStance)
	stanceDirective := ""
	if stance != "" {
		stanceDirective = fmt.Sprintf(" You are representing and protecting the legal/commercial interests of the %s. Evaluate risk, unacceptable triggers, and missing protections from the %s's perspective.", stance, stance)
	}

	systemPrompt := "You are a Singapore contract playbook compliance assistant." + stanceDirective +
		" Evaluate the provided contract against every active playbook rule. Set status to PASS if compliant, FLAGGED if it violates target_position or triggers unacceptable_triggers (include an exact verbatim substring from the contract in exact_quote), or MISSING_CLAUSE if required terms are absent (set exact_quote to empty string). Keep plain_explanation concise (1-2 sentences)."

	maxChars := opts.MaxChunkChars
	if maxChars <= 0 {
		maxChars = DefaultMaxChunkChars
	}
	chunks := ChunkContract(contractText, maxChars)
	estTokens := EstimateTokens(contractText)

	chunkResults := make([][]playbook.AuditFinding, 0, len(chunks))

	for cIdx, chunkText := range chunks {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		msg := fmt.Sprintf("Pass 1/2: Auditing contract against %d active Singapore rules...", len(activeRules))
		if len(chunks) > 1 {
			msg = fmt.Sprintf("Pass 1/2: Auditing section chunk %d/%d against %d rules...", cIdx+1, len(chunks), len(activeRules))
		}
		emit(ReviewProgress{
			Stage:       "pass1_audit",
			Message:     msg,
			Completed:   cIdx,
			Total:       len(chunks),
			Chunk:       cIdx + 1,
			TotalChunks: len(chunks),
		})

		chunkLabel := "CONTRACT TEXT"
		if len(chunks) > 1 {
			chunkLabel = fmt.Sprintf("CONTRACT SECTION %d OF %d", cIdx+1, len(chunks))
		}
		userPrompt := fmt.Sprintf("ACTIVE PLAYBOOK RULES:\n%s\n\n%s:\n%s", string(rulesJSON), chunkLabel, chunkText)

		var pass1 auditPassOutput
		if err := e.Client.GenerateStructured(ctx, systemPrompt, userPrompt, auditSchema, &pass1); err != nil {
			emit(ReviewProgress{Stage: "error", Message: err.Error()})
			return nil, fmt.Errorf("pass 1 audit failed (chunk %d/%d): %w", cIdx+1, len(chunks), err)
		}

		// Normalize statuses/severities and verify quotes against the full contract text
		for i := range pass1.Findings {
			f := &pass1.Findings[i]
			f.Status = normalizeStatus(f.Status)
			f.Severity = normalizeSeverity(f.Severity)
			f.ExactQuote = strings.TrimSpace(f.ExactQuote)

			if f.ExactQuote != "" {
				if _, _, verbatim, ok := MatchContractSpan(contractText, f.ExactQuote); ok {
					f.ExactQuote = verbatim
					f.QuoteVerified = true
				}
			}
		}

		chunkResults = append(chunkResults, pass1.Findings)
	}

	var mergedFindings []playbook.AuditFinding
	if len(chunkResults) == 1 {
		mergedFindings = chunkResults[0]
	} else {
		mergedFindings = MergeChunkFindings(activeRules, chunkResults)
	}

	flaggedCount := 0
	missingCount := 0
	redlineTargets := 0
	for i := range mergedFindings {
		switch mergedFindings[i].Status {
		case "FLAGGED":
			flaggedCount++
			redlineTargets++
		case "MISSING_CLAUSE":
			missingCount++
			redlineTargets++
		}
	}

	if opts.GenerateRedlines && redlineTargets > 0 {
		ruleMap := make(map[string]playbook.Rule, len(activeRules))
		for _, r := range activeRules {
			ruleMap[r.ID] = r
		}

		emit(ReviewProgress{
			Stage:       "pass2_redlines",
			Message:     fmt.Sprintf("Pass 2/2: Drafting balanced fallback clauses (0/%d)...", redlineTargets),
			Completed:   0,
			Total:       redlineTargets,
			TotalChunks: len(chunks),
		})

		sem := make(chan struct{}, e.Concurrency)
		var wg sync.WaitGroup
		var doneCount atomic.Int32

		// Bound contract context passed into Pass 2 redline prompt so long contracts stay fast and within ctx
		redlineContext := contractText
		if len(redlineContext) > DefaultMaxChunkChars {
			redlineContext = redlineContext[:DefaultMaxChunkChars] + "\n...[truncated for redline context]..."
		}

		for i := range mergedFindings {
			finding := &mergedFindings[i]
			if finding.Status != "FLAGGED" && finding.Status != "MISSING_CLAUSE" {
				continue
			}
			wg.Add(1)
			go func(f *playbook.AuditFinding) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-sem }()

				rule := ruleMap[f.RuleID]
				rl, err := e.draftSingleRedline(ctx, pb.Jurisdiction, stance, rule, *f, redlineContext)
				if err == nil && rl != nil {
					rl.ActionType = strings.ToUpper(strings.TrimSpace(rl.ActionType))
					if rl.ActionType != "REPLACE" && rl.ActionType != "INSERT" {
						if f.Status == "MISSING_CLAUSE" {
							rl.ActionType = "INSERT"
						} else {
							rl.ActionType = "REPLACE"
						}
					}
					f.Redline = rl
				}

				done := int(doneCount.Add(1))
				emit(ReviewProgress{
					Stage:       "pass2_redlines",
					Message:     fmt.Sprintf("Pass 2/2: Drafting balanced fallback clauses (%d/%d)...", done, redlineTargets),
					Completed:   done,
					Total:       redlineTargets,
					TotalChunks: len(chunks),
					ActiveRule:  f.RuleID,
				})
			}(finding)
		}
		wg.Wait()

		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	emit(ReviewProgress{
		Stage:       "done",
		Message:     "Review complete",
		Completed:   redlineTargets,
		Total:       redlineTargets,
		TotalChunks: len(chunks),
	})

	return &playbook.AuditReport{
		PlaybookName:    pb.Name,
		ModelUsed:       e.Client.Model,
		PartyStance:     stance,
		ChunkCount:      len(chunks),
		EstimatedTokens: estTokens,
		TotalRules:      len(activeRules),
		FlaggedCount:    flaggedCount,
		MissingCount:    missingCount,
		Findings:        mergedFindings,
	}, nil
}

func (e *Engine) draftSingleRedline(ctx context.Context, jurisdiction, partyStance string, rule playbook.Rule, finding playbook.AuditFinding, contractText string) (*playbook.Redline, error) {
	if jurisdiction == "" {
		jurisdiction = "Singapore"
	}
	stanceClause := ""
	if partyStance != "" {
		stanceClause = fmt.Sprintf(" Draft from the perspective of protecting the %s while remaining commercially reasonable.", partyStance)
	}
	sysPrompt := fmt.Sprintf("You draft practical, balanced fallback clauses for %s contracts aligned with the playbook target_position.%s", jurisdiction, stanceClause)
	actionHint := "REPLACE"
	if finding.Status == "MISSING_CLAUSE" {
		actionHint = "INSERT"
	}
	userPrompt := fmt.Sprintf(
		"Rule: %s (%s)\nParty Stance: %s\nTarget Position: %s\nStatute Reference: %s\nFinding Status: %s\nFinding Explanation: %s\nExact Quote: %s\nAction Hint: %s\n\nContract Context:\n%s",
		rule.Title, rule.Category, partyStance, rule.TargetPosition, rule.StatuteReference,
		finding.Status, finding.PlainExplanation, finding.ExactQuote, actionHint, contractText,
	)

	var rl playbook.Redline
	if err := e.Client.GenerateStructured(ctx, sysPrompt, userPrompt, redlineSchema, &rl); err != nil {
		return nil, err
	}
	return &rl, nil
}

func normalizeStatus(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "PASS":
		return "PASS"
	case "MISSING_CLAUSE", "MISSING":
		return "MISSING_CLAUSE"
	default:
		return "FLAGGED"
	}
}

func normalizeSeverity(s playbook.Severity) playbook.Severity {
	switch strings.ToUpper(strings.TrimSpace(string(s))) {
	case "HIGH":
		return playbook.SeverityHigh
	case "LOW":
		return playbook.SeverityLow
	default:
		return playbook.SeverityMedium
	}
}

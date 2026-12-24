package reviewer

import (
	"regexp"
	"strings"

	"github.com/yourusername/sg-playbook-reviewer/internal/playbook"
)

const DefaultMaxChunkChars = 14000 // ~3,500 tokens per Pass 1 chunk (safe for 8k-16k local context windows)

var reSectionHeading = regexp.MustCompile(`(?m)^\s*(?:(?:ARTICLE|SECTION|CLAUSE|SCHEDULE|PART)\s+[0-9IVXLC]+|[0-9]{1,2}\.\s+[A-Z])`)

// EstimateTokens provides a fast, conservative token estimate for English legal contracts (~4 chars/token).
func EstimateTokens(text string) int {
	n := len(strings.TrimSpace(text))
	if n == 0 {
		return 0
	}
	return (n + 3) / 4
}

// ChunkContract splits a long contract along natural section/clause headings or paragraph boundaries
// so no single Pass 1 prompt exceeds maxChunkChars. Short contracts return a single chunk unchanged.
func ChunkContract(text string, maxChunkChars int) []string {
	if maxChunkChars <= 0 {
		maxChunkChars = DefaultMaxChunkChars
	}
	trimmed := strings.TrimSpace(text)
	if len(trimmed) <= maxChunkChars {
		return []string{text}
	}

	// Split into logical blocks by blank lines first, grouping section headings with their body
	rawBlocks := strings.Split(strings.ReplaceAll(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\r", "\n"), "\n\n")
	sections := make([]string, 0, len(rawBlocks))
	var curSec strings.Builder

	for _, blk := range rawBlocks {
		blk = strings.TrimSpace(blk)
		if blk == "" {
			continue
		}
		if curSec.Len() > 0 && reSectionHeading.MatchString(blk) {
			sections = append(sections, curSec.String())
			curSec.Reset()
		}
		if curSec.Len() > 0 {
			curSec.WriteString("\n\n")
		}
		curSec.WriteString(blk)
	}
	if curSec.Len() > 0 {
		sections = append(sections, curSec.String())
	}

	// Pack sections greedily into chunks <= maxChunkChars
	var chunks []string
	var curChunk strings.Builder
	for _, sec := range sections {
		if len(sec) > maxChunkChars {
			if curChunk.Len() > 0 {
				chunks = append(chunks, curChunk.String())
				curChunk.Reset()
			}
			// Hard-split oversized single section cleanly at line or word boundaries
			chunks = append(chunks, splitOversizedBlock(sec, maxChunkChars)...)
			continue
		}

		if curChunk.Len() > 0 && curChunk.Len()+2+len(sec) > maxChunkChars {
			chunks = append(chunks, curChunk.String())
			curChunk.Reset()
		}
		if curChunk.Len() > 0 {
			curChunk.WriteString("\n\n")
		}
		curChunk.WriteString(sec)
	}
	if curChunk.Len() > 0 {
		chunks = append(chunks, curChunk.String())
	}
	if len(chunks) == 0 {
		return []string{text}
	}
	return chunks
}

func splitOversizedBlock(block string, maxChars int) []string {
	var parts []string
	rem := block
	for len(rem) > maxChars {
		cut := maxChars
		if nl := strings.LastIndex(rem[:cut], "\n"); nl > maxChars/2 {
			cut = nl
		} else if sp := strings.LastIndex(rem[:cut], " "); sp > maxChars/2 {
			cut = sp
		}
		parts = append(parts, strings.TrimSpace(rem[:cut]))
		rem = strings.TrimSpace(rem[cut:])
	}
	if rem != "" {
		parts = append(parts, rem)
	}
	return parts
}

// MergeChunkFindings deduplicates Pass 1 findings across multiple chunks by rule_id.
// Priority order for legal accuracy:
//   - FLAGGED beats PASS and MISSING_CLAUSE (a violation in any section flags the rule)
//   - PASS beats MISSING_CLAUSE (if the required clause appears and complies in another section, it is NOT missing)
//   - MISSING_CLAUSE is kept only if no chunk found the clause compliant or violated.
// Among two FLAGGED findings for the same rule, higher severity and verified quotes take precedence.
func MergeChunkFindings(activeRules []playbook.Rule, chunkResults [][]playbook.AuditFinding) []playbook.AuditFinding {
	bestByID := make(map[string]playbook.AuditFinding, len(activeRules))
	order := make([]string, 0, len(activeRules))
	for _, r := range activeRules {
		order = append(order, r.ID)
	}

	for _, findings := range chunkResults {
		for _, f := range findings {
			existing, ok := bestByID[f.RuleID]
			if !ok {
				bestByID[f.RuleID] = f
				if !containsStr(order, f.RuleID) {
					order = append(order, f.RuleID)
				}
				continue
			}
			if findingBeats(f, existing) {
				bestByID[f.RuleID] = f
			}
		}
	}

	merged := make([]playbook.AuditFinding, 0, len(bestByID))
	for _, id := range order {
		if f, ok := bestByID[id]; ok {
			merged = append(merged, f)
		}
	}
	return merged
}

func findingBeats(cand, cur playbook.AuditFinding) bool {
	cRank := statusRank(cand.Status)
	curRank := statusRank(cur.Status)
	if cRank != curRank {
		return cRank > curRank
	}
	// Tie-breaker: higher severity, then verified verbatim quote
	if severityRank(cand.Severity) != severityRank(cur.Severity) {
		return severityRank(cand.Severity) > severityRank(cur.Severity)
	}
	if cand.QuoteVerified != cur.QuoteVerified {
		return cand.QuoteVerified
	}
	return false
}

func statusRank(status string) int {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "FLAGGED":
		return 3
	case "PASS":
		return 2
	case "MISSING_CLAUSE":
		return 1
	default:
		return 0
	}
}

func severityRank(sev playbook.Severity) int {
	switch sev {
	case playbook.SeverityHigh:
		return 3
	case playbook.SeverityMedium:
		return 2
	case playbook.SeverityLow:
		return 1
	default:
		return 0
	}
}

func containsStr(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

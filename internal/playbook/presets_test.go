package playbook_test

import (
	"strings"
	"testing"

	"github.com/yourusername/sg-playbook-reviewer/internal/playbook"
)

func TestPresetPlaybooks_AllValidOfflineWithSamples(t *testing.T) {
	presets, err := playbook.PresetPlaybooks()
	if err != nil {
		t.Fatalf("PresetPlaybooks failed: %v", err)
	}
	if len(presets) < 4 {
		t.Fatalf("expected at least 4 preset playbooks, got %d", len(presets))
	}
	if presets[0].ID != "sg-tenancy" {
		t.Errorf("expected first preset to be sg-tenancy, got %s", presets[0].ID)
	}

	seenIDs := make(map[string]bool)
	for _, p := range presets {
		if p.ID == "" || p.Label == "" || p.DefaultQuery == "" {
			t.Errorf("preset missing metadata: %+v", p)
		}
		if seenIDs[p.ID] {
			t.Errorf("duplicate preset ID: %s", p.ID)
		}
		seenIDs[p.ID] = true
		if len(p.Playbook.Rules) == 0 {
			t.Errorf("preset %s has no rules", p.ID)
		}
		if len(p.Samples) == 0 {
			t.Errorf("preset %s must include at least one demo sample contract", p.ID)
		}
		for _, s := range p.Samples {
			if strings.TrimSpace(s.Text) == "" || s.Filename == "" || s.Format == "" {
				t.Errorf("preset %s has incomplete sample: %+v", p.ID, s)
			}
		}
	}

	updates := playbook.RegulatoryUpdates()
	if len(updates) == 0 {
		t.Errorf("expected curated Singapore regulatory updates")
	}
}

package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yourusername/sg-playbook-reviewer/internal/elefant"
	"github.com/yourusername/sg-playbook-reviewer/internal/reviewer"
)

func TestLifecycleController_ReloadCancelsShutdown(t *testing.T) {
	lc := newLifecycleController(80 * time.Millisecond)

	// Simulate F5 reload: beforeunload schedules shutdown, then GET / calls Touch() within grace window
	lc.ScheduleShutdown()
	time.Sleep(25 * time.Millisecond)
	lc.Touch()

	select {
	case <-lc.Done():
		t.Fatal("expected Touch() during grace period to cancel shutdown, but server shut down")
	case <-time.After(140 * time.Millisecond):
		// Pass: shutdown was cancelled
	}
}

func TestLifecycleController_CloseTriggersShutdown(t *testing.T) {
	lc := newLifecycleController(40 * time.Millisecond)
	lc.ScheduleShutdown()

	select {
	case <-lc.Done():
		// Pass: shutdown signalled cleanly after grace window
	case <-time.After(300 * time.Millisecond):
		t.Fatal("expected shutdown to fire after grace period elapsed")
	}
}

func TestProgressStore_SetAndGet(t *testing.T) {
	ps := newProgressStore()
	if p := ps.Get("missing"); p.Stage != "idle" {
		t.Fatalf("expected idle stage for missing id, got %s", p.Stage)
	}

	ps.Set("rev_1", reviewer.ReviewProgress{
		Stage:     "pass2_redlines",
		Message:   "Drafting 1/3",
		Completed: 1,
		Total:     3,
	})

	got := ps.Get("rev_1")
	if got.Stage != "pass2_redlines" || got.Completed != 1 || got.Total != 3 {
		t.Fatalf("unexpected progress: %+v", got)
	}
}

func TestFriendlyErrorMessages(t *testing.T) {
	if msg := friendlyOllamaError(errors.New("dial tcp 127.0.0.1:11434: connectex: connection refused"), "qwen3.5:4b"); !strings.Contains(msg, "ollama serve") {
		t.Errorf("expected actionable Ollama offline guidance, got: %s", msg)
	}
	if msg := friendlyOllamaError(errors.New(`ollama HTTP 404: {"error":"model 'qwen3.5:4b' not found"}`), "qwen3.5:4b"); !strings.Contains(msg, "ollama pull qwen3.5:4b") {
		t.Errorf("expected actionable model pull guidance, got: %s", msg)
	}
	if msg := friendlyElefantError(elefant.ErrRateLimited); !strings.Contains(strings.ToLower(msg), "rate limit") {
		t.Errorf("expected rate limit guidance, got: %s", msg)
	}
}

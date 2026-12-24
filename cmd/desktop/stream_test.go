package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yourusername/sg-playbook-reviewer/internal/elefant"
	"github.com/yourusername/sg-playbook-reviewer/internal/exporter"
	"github.com/yourusername/sg-playbook-reviewer/internal/playbook"
)

func TestSSEReviewStream_EmitsProgressAndComplete(t *testing.T) {
	mockOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content := `{"findings":[{"rule_id":"SG-TA-01","rule_title":"Stamp Duty","status":"PASS","severity":"HIGH","exact_quote":"","statute_reference":"SDA 1929","plain_explanation":"Compliant."}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message":     map[string]string{"role": "assistant", "content": content},
			"done_reason": "stop",
		})
	}))
	defer mockOllama.Close()

	presets, _ := playbook.PresetPlaybooks()
	mux := buildServerMux(&serverDeps{
		ollamaURL:     mockOllama.URL,
		defaultModel:  "qwen3.5:4b",
		elefantClient: elefant.NewClient(""),
		presets:       presets,
		defaultPB:     &presets[0].Playbook,
		lifecycle:     newLifecycleController(2 * time.Second),
		progress:      newProgressStore(),
		docxStore:     newDOCXSessionStore(4),
	})

	body := `{"contract_text":"Stamp duty paid within 14 days to IRAS.","generate_redlines":false,"party_stance":"Tenant"}`
	req := httptest.NewRequest(http.MethodPost, "/api/review/stream", strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Errorf("expected text/event-stream header, got %q", rec.Header().Get("Content-Type"))
	}
	respText := rec.Body.String()
	if !strings.Contains(respText, "event: progress") || !strings.Contains(respText, "event: complete") {
		t.Errorf("expected SSE progress and complete events, got:\n%s", respText)
	}
	if !strings.Contains(respText, `"party_stance":"Tenant"`) {
		t.Errorf("expected party_stance in completed SSE payload, got:\n%s", respText)
	}
}

func TestSSEReviewStream_InstantCancellation(t *testing.T) {
	reachedOllama := make(chan struct{}, 1)
	ollamaCancelled := make(chan struct{}, 1)

	mockOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Drain request body (as real Ollama does) so Go's HTTP/1.1 server activates background client-disconnect detection.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case reachedOllama <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
			select {
			case ollamaCancelled <- struct{}{}:
			default:
			}
		case <-time.After(3 * time.Second):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer func() {
		mockOllama.CloseClientConnections()
		mockOllama.Close()
	}()

	presets, _ := playbook.PresetPlaybooks()
	mux := buildServerMux(&serverDeps{
		ollamaURL:     mockOllama.URL,
		defaultModel:  "qwen3.5:4b",
		elefantClient: elefant.NewClient(""),
		presets:       presets,
		defaultPB:     &presets[0].Playbook,
		lifecycle:     newLifecycleController(2 * time.Second),
		progress:      newProgressStore(),
		docxStore:     newDOCXSessionStore(4),
	})

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/review/stream", strings.NewReader(`{"contract_text":"Sample tenancy clause.","generate_redlines":false}`)).WithContext(ctx)
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		mux.ServeHTTP(rec, req)
		close(done)
	}()

	select {
	case <-reachedOllama:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for review to reach mock Ollama")
	}

	cancel()

	select {
	case <-done:
		// SSE handler returned immediately on cancel
	case <-time.After(1 * time.Second):
		t.Fatal("SSE review handler did not abort promptly on context cancellation")
	}

	select {
	case <-ollamaCancelled:
		// Upstream Ollama HTTP connection closed promptly on cancel
	case <-time.After(1 * time.Second):
		t.Fatal("expected upstream Ollama request context to be cancelled")
	}
}

func TestUploadAndInPlaceDOCXExportFlow(t *testing.T) {
	presets, _ := playbook.PresetPlaybooks()
	mux := buildServerMux(&serverDeps{
		ollamaURL:     "http://127.0.0.1:11434",
		defaultModel:  "qwen3.5:4b",
		elefantClient: elefant.NewClient(""),
		presets:       presets,
		defaultPB:     &presets[0].Playbook,
		lifecycle:     newLifecycleController(2 * time.Second),
		progress:      newProgressStore(),
		docxStore:     newDOCXSessionStore(4),
	})

	// 1. Create a valid .docx and upload it via POST /api/upload
	origBytes, _, _, err := exporter.ExportDocument(exporter.DocumentExportOptions{
		Format:        "docx",
		Mode:          "finalized",
		DocumentTitle: "Client_Lease",
		FinalizedText: "1. TERM\nFixed term of one (1) month under California law.",
	})
	if err != nil {
		t.Fatalf("create fixture docx: %v", err)
	}

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, _ := mw.CreateFormFile("file", "Client_Lease.docx")
	_, _ = fw.Write(origBytes)
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/api/upload", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	mux.ServeHTTP(upRec, upReq)

	if upRec.Code != http.StatusOK {
		t.Fatalf("upload failed (%d): %s", upRec.Code, upRec.Body.String())
	}

	var upResp struct {
		Text   string `json:"text"`
		Format string `json:"format"`
		DocID  string `json:"doc_id"`
	}
	if err := json.Unmarshal(upRec.Body.Bytes(), &upResp); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	if upResp.DocID == "" {
		t.Fatal("expected non-empty doc_id for uploaded .docx")
	}

	// 2. Export redlined .docx referencing doc_id (triggers in-place XML patching)
	expPayload, _ := json.Marshal(exporter.DocumentExportOptions{
		Format:        "docx",
		Mode:          "redlined",
		DocumentTitle: "Client_Lease",
		DocID:         upResp.DocID,
		OriginalText:  upResp.Text,
		FinalizedText: upResp.Text,
		AppliedEdits: []exporter.AppliedEdit{
			{
				RuleID:         "SG-TA-02",
				RuleTitle:      "Minimum Stay",
				ActionType:     "REPLACE",
				OriginalQuote:  "one (1) month",
				ProposedClause: "twelve (12) months",
			},
		},
	})
	expReq := httptest.NewRequest(http.MethodPost, "/api/export", bytes.NewReader(expPayload))
	expRec := httptest.NewRecorder()
	mux.ServeHTTP(expRec, expReq)

	if expRec.Code != http.StatusOK {
		t.Fatalf("export failed (%d): %s", expRec.Code, expRec.Body.String())
	}
	if !strings.Contains(expRec.Header().Get("X-Export-Filename"), "Client_Lease_redlined.docx") {
		t.Errorf("unexpected export filename: %q", expRec.Header().Get("X-Export-Filename"))
	}
}

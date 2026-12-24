package elefant_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yourusername/sg-playbook-reviewer/internal/elefant"
)

func TestSearchSingaporeLaw_PrioritizesSGLegislationAndCases(t *testing.T) {
	var capturedKey string
	var capturedQuery string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/integrations/search/unified" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		capturedKey = r.Header.Get("X-API-Key")
		var req struct {
			Query string `json:"query"`
			Size  int    `json:"size"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		capturedQuery = req.Query

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"items": [
				{
					"collection": "us.legislation",
					"source": {
						"url": "https://www.govinfo.gov/app/details/USCODE-2024-title22",
						"title": "Title 22 US Code",
						"body": "Unrelated US provision",
						"date": "2024-12-31"
					}
				},
				{
					"collection": "sg.cases",
					"source": {
						"url": "https://www.elitigation.sg/gd/s/2011_SGCA_1",
						"title": "Holcim (Singapore) Pte Ltd v Precise Development Pte Ltd",
						"body": "The governing legal principle relating to force majeure clauses.",
						"date": "2011-01-19"
					}
				},
				{
					"collection": "sg.legislation",
					"source": {
						"url": "https://sso.agc.gov.sg/Act/SDA1929",
						"title": "Stamp Duties Act 1929",
						"body": "No instrument chargeable with duty shall be admitted in evidence unless duly stamped.",
						"date": "2024-01-01"
					}
				},
				{
					"collection": "kr.cases",
					"source": {
						"url": "https://portal.scourt.go.kr/case",
						"title": "Korean Case",
						"body": "Non-Singapore case",
						"date": "2018-12-21"
					}
				}
			]
		}`))
	}))
	defer srv.Close()

	client := elefant.NewClient("test-secret-key")
	client.BaseURL = srv.URL

	auths, err := client.SearchSingaporeLaw(context.Background(), "stamp duty force majeure", 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if capturedKey != "test-secret-key" {
		t.Errorf("expected X-API-Key header to match, got %q", capturedKey)
	}
	if capturedQuery != "stamp duty force majeure" {
		t.Errorf("unexpected query: %q", capturedQuery)
	}

	// Should filter out US/KR items when SG authorities exist, and rank legislation before cases
	if len(auths) != 2 {
		t.Fatalf("expected 2 prioritized SG authorities, got %d: %+v", len(auths), auths)
	}
	if auths[0].Kind != "legislation" || !strings.Contains(auths[0].URL, "sso.agc.gov.sg") {
		t.Errorf("expected first item to be sg.legislation, got %+v", auths[0])
	}
	if auths[1].Kind != "case" || !strings.Contains(auths[1].URL, "elitigation.sg") {
		t.Errorf("expected second item to be sg.cases, got %+v", auths[1])
	}
}

func TestSearchSingaporeLaw_EnforcesMaxQueryLengthPrivacyGuard(t *testing.T) {
	var sentLen int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sentLen = len(req.Query)
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()

	client := elefant.NewClient("test-key")
	client.BaseURL = srv.URL

	hugeText := strings.Repeat("confidential client contract text ", 50)
	_, err := client.SearchSingaporeLaw(context.Background(), hugeText, 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sentLen > elefant.MaxQueryLength {
		t.Errorf("query was not capped to MaxQueryLength (%d), sent %d bytes", elefant.MaxQueryLength, sentLen)
	}
}

func TestSearchSingaporeLaw_MissingKeyAndRateLimit(t *testing.T) {
	// Missing key returns ErrNotConfigured gracefully
	unconfigured := elefant.NewClient("")
	if unconfigured.IsConfigured() {
		t.Fatal("expected IsConfigured() == false for empty API key")
	}
	_, err := unconfigured.SearchSingaporeLaw(context.Background(), "PDPA", 5)
	if !errors.Is(err, elefant.ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured, got %v", err)
	}

	// HTTP 429 returns ErrRateLimited
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	client := elefant.NewClient("test-key")
	client.BaseURL = srv.URL
	_, err = client.SearchSingaporeLaw(context.Background(), "PDPA", 5)
	if !errors.Is(err, elefant.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got %v", err)
	}
}

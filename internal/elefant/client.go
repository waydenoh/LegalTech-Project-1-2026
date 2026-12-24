package elefant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	DefaultBaseURL = "https://elefant.legal"
	MaxQueryLength = 240
)

var (
	ErrNotConfigured = errors.New("ELEFANT_API_KEY is not configured; using offline embedded playbooks")
	ErrRateLimited   = errors.New("elefant API rate limit reached")
)

// Client calls Elefant Legal's unified search endpoint for live Singapore statutes and cases.
// By design, this client ONLY accepts short regulation/topic queries — never contract text.
type Client struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
}

func NewClient(apiKey string) *Client {
	return &Client{
		BaseURL: DefaultBaseURL,
		APIKey:  strings.TrimSpace(apiKey),
		HTTPClient: &http.Client{
			Timeout: 25 * time.Second,
		},
	}
}

func (c *Client) IsConfigured() bool {
	return c != nil && strings.TrimSpace(c.APIKey) != ""
}

// Authority represents a normalized legislation or case law authority returned by Elefant.
type Authority struct {
	Collection  string `json:"collection"`
	Kind        string `json:"kind"` // "legislation", "case", "other"
	Title       string `json:"title"`
	URL         string `json:"url"`
	Date        string `json:"date"`
	Snippet     string `json:"snippet"`
	SourceLabel string `json:"source_label"` // e.g. "Singapore Statutes Online", "eLitigation SG"
	IsSingapore bool   `json:"is_singapore"`
}

type searchRequest struct {
	Query string `json:"query"`
	Size  int    `json:"size"`
}

type searchResponse struct {
	Items []struct {
		Collection string `json:"collection"`
		Source     struct {
			URL   string `json:"url"`
			Body  string `json:"body"`
			Title string `json:"title"`
			Date  string `json:"date"`
		} `json:"source"`
	} `json:"items"`
}

// SearchSingaporeLaw queries Elefant's unified legal search endpoint for a legal topic
// and prioritizes Singapore statutes (sg.legislation / sso.agc.gov.sg) and cases (sg.cases / elitigation.sg).
func (c *Client) SearchSingaporeLaw(ctx context.Context, query string, size int) ([]Authority, error) {
	if !c.IsConfigured() {
		return nil, ErrNotConfigured
	}

	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("search topic query is required")
	}
	if len(query) > MaxQueryLength {
		query = strings.TrimSpace(query[:MaxQueryLength])
	}
	if size <= 0 {
		size = 12
	}
	if size > 25 {
		size = 25
	}

	payload, err := json.Marshal(searchRequest{
		Query: query,
		Size:  size,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal elefant request: %w", err)
	}

	endpoint := strings.TrimRight(c.BaseURL, "/") + "/api/integrations/search/unified"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("create elefant request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", c.APIKey)
	req.Header.Set("User-Agent", "legal-llama-desktop/1.0")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("elefant API unreachable: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		retryAfter := resp.Header.Get("Retry-After")
		if retryAfter != "" {
			return nil, fmt.Errorf("%w (retry after %s seconds)", ErrRateLimited, retryAfter)
		}
		return nil, ErrRateLimited
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read elefant response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("elefant HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}

	var parsed searchResponse
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return nil, fmt.Errorf("decode elefant response: %w", err)
	}

	return prioritizeSingaporeAuthorities(parsed), nil
}

func prioritizeSingaporeAuthorities(parsed searchResponse) []Authority {
	sgItems := make([]Authority, 0, len(parsed.Items))
	otherItems := make([]Authority, 0, len(parsed.Items))
	seen := make(map[string]bool)

	for _, it := range parsed.Items {
		title := strings.TrimSpace(it.Source.Title)
		urlStr := strings.TrimSpace(it.Source.URL)
		if title == "" && urlStr == "" {
			continue
		}

		dedupKey := strings.ToLower(urlStr + "|" + title)
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		colLower := strings.ToLower(strings.TrimSpace(it.Collection))
		urlLower := strings.ToLower(urlStr)

		auth := Authority{
			Collection: it.Collection,
			Title:      title,
			URL:        urlStr,
			Date:       strings.TrimSpace(it.Source.Date),
			Snippet:    cleanSnippet(it.Source.Body, 340),
		}

		switch {
		case colLower == "sg.legislation" || strings.Contains(urlLower, "sso.agc.gov.sg"):
			auth.Kind = "legislation"
			auth.SourceLabel = "Singapore Statutes Online"
			auth.IsSingapore = true
			sgItems = append(sgItems, auth)
		case colLower == "sg.cases" || strings.Contains(urlLower, "elitigation.sg"):
			auth.Kind = "case"
			auth.SourceLabel = "eLitigation SG"
			auth.IsSingapore = true
			sgItems = append(sgItems, auth)
		default:
			auth.Kind = "other"
			auth.SourceLabel = it.Collection
			auth.IsSingapore = false
			otherItems = append(otherItems, auth)
		}
	}

	// Sort Singapore items: legislation first, then cases, newest date first within each kind
	sort.SliceStable(sgItems, func(i, j int) bool {
		if sgItems[i].Kind != sgItems[j].Kind {
			return sgItems[i].Kind == "legislation"
		}
		return sgItems[i].Date > sgItems[j].Date
	})

	if len(sgItems) > 0 {
		return sgItems
	}
	if len(otherItems) > 5 {
		return otherItems[:5]
	}
	return otherItems
}

func cleanSnippet(body string, maxLen int) string {
	s := strings.Join(strings.Fields(body), " ")
	if len(s) <= maxLen {
		return s
	}
	cut := s[:maxLen]
	if idx := strings.LastIndex(cut, " "); idx > maxLen-40 {
		cut = cut[:idx]
	}
	return strings.TrimSpace(cut) + "..."
}

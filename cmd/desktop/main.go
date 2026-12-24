package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yourusername/sg-playbook-reviewer/internal/elefant"
	"github.com/yourusername/sg-playbook-reviewer/internal/exporter"
	"github.com/yourusername/sg-playbook-reviewer/internal/llm"
	"github.com/yourusername/sg-playbook-reviewer/internal/parser"
	"github.com/yourusername/sg-playbook-reviewer/internal/playbook"
	"github.com/yourusername/sg-playbook-reviewer/internal/reviewer"
	"github.com/yourusername/sg-playbook-reviewer/web"
)

type reviewRequest struct {
	Playbook         *playbook.Playbook `json:"playbook"`
	ContractText     string             `json:"contract_text"`
	GenerateRedlines bool               `json:"generate_redlines"`
	Model            string             `json:"model"`
	PartyStance      string             `json:"party_stance,omitempty"`
	ReviewID         string             `json:"review_id,omitempty"`
}

type elefantSearchReq struct {
	Query string `json:"query"`
	Size  int    `json:"size"`
}

type elefantSynthesizeReq struct {
	Topic       string              `json:"topic"`
	Model       string              `json:"model"`
	Authorities []elefant.Authority `json:"authorities"`
}

type serverDeps struct {
	ollamaURL     string
	defaultModel  string
	elefantClient *elefant.Client
	presets       []playbook.Preset
	defaultPB     *playbook.Playbook
	lifecycle     *lifecycleController
	progress      *progressStore
	docxStore     *docxSessionStore
}

func main() {
	// Load optional .env (e.g. ELEFANT_API_KEY) gracefully; missing .env is never an error
	loadDotEnv()

	ollamaURL := os.Getenv("OLLAMA_URL")
	if ollamaURL == "" {
		ollamaURL = "http://localhost:11434"
	}
	defaultModel := os.Getenv("OLLAMA_MODEL")
	if defaultModel == "" {
		defaultModel = "qwen3.5:4b"
	}

	presets, err := playbook.PresetPlaybooks()
	if err != nil {
		log.Fatalf("failed to load embedded preset playbooks: %v", err)
	}

	deps := &serverDeps{
		ollamaURL:     ollamaURL,
		defaultModel:  defaultModel,
		elefantClient: elefant.NewClient(os.Getenv("ELEFANT_API_KEY")),
		presets:       presets,
		defaultPB:     &presets[0].Playbook,
		lifecycle:     newLifecycleController(2500 * time.Millisecond),
		progress:      newProgressStore(),
		docxStore:     newDOCXSessionStore(6),
	}

	mux := buildServerMux(deps)

	// Bind to a free ephemeral port so multiple launches never collide
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatalf("failed to bind local port: %v", err)
	}
	appURL := fmt.Sprintf("http://%s", listener.Addr().String())

	srv := &http.Server{Handler: mux}
	go func() {
		_ = srv.Serve(listener)
	}()

	// Launch as a standalone Windows desktop window (Edge WebView app mode)
	cmd := launchDesktopWindow(appURL)
	if cmd != nil {
		go func() {
			_ = cmd.Wait()
			time.Sleep(1500 * time.Millisecond)
			if deps.lifecycle.LastPingAge() > 3*time.Second {
				deps.lifecycle.ScheduleShutdown()
			}
		}()
	}

	<-deps.lifecycle.Done()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func buildServerMux(d *serverDeps) *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		w.WriteHeader(http.StatusNoContent)
	})

	// Schedule shutdown with a 2.5s grace period; cancelled automatically if the window reloads (F5/Ctrl+R).
	mux.HandleFunc("POST /api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
		d.lifecycle.ScheduleShutdown()
	})

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		client := llm.NewOllamaClient(d.ollamaURL, d.defaultModel)
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		models, err := client.ListModels(ctx)
		errMsg := ""
		if err != nil {
			errMsg = friendlyOllamaError(err, d.defaultModel)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":             "ok",
			"ollama_url":         d.ollamaURL,
			"default_model":      d.defaultModel,
			"models":             models,
			"ollama_err":         errMsg,
			"elefant_configured": d.elefantClient.IsConfigured(),
		})
	})

	mux.HandleFunc("GET /api/playbook", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		writeJSON(w, http.StatusOK, d.defaultPB)
	})

	mux.HandleFunc("GET /api/playbooks", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		writeJSON(w, http.StatusOK, map[string]any{
			"presets":            d.presets,
			"elefant_configured": d.elefantClient.IsConfigured(),
		})
	})

	mux.HandleFunc("GET /api/updates", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		writeJSON(w, http.StatusOK, map[string]any{
			"updates": playbook.RegulatoryUpdates(),
		})
	})

	mux.HandleFunc("GET /api/review/progress", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		writeJSON(w, http.StatusOK, d.progress.Get(id))
	})

	// Live Singapore Law search via Elefant Legal (sends ONLY topic query, NEVER contract text)
	mux.HandleFunc("POST /api/elefant/search", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)

		var req elefantSearchReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid search JSON request"})
			return
		}
		req.Query = strings.TrimSpace(req.Query)
		if req.Query == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "query topic is required"})
			return
		}

		if !d.elefantClient.IsConfigured() {
			writeJSON(w, http.StatusOK, map[string]any{
				"query":       req.Query,
				"configured":  false,
				"authorities": []elefant.Authority{},
				"warning":     "Elefant API key not configured in .env. Add ELEFANT_API_KEY to enable live sso.agc.gov.sg / elitigation.sg lookups; offline playbooks remain fully active.",
			})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()

		authorities, err := d.elefantClient.SearchSingaporeLaw(ctx, req.Query, req.Size)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"query":       req.Query,
				"configured":  true,
				"authorities": []elefant.Authority{},
				"warning":     friendlyElefantError(err),
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"query":       req.Query,
			"configured":  true,
			"authorities": authorities,
		})
	})

	// Synthesize toggleable playbook rules from live Elefant SG authorities using local Ollama
	mux.HandleFunc("POST /api/elefant/synthesize", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)

		var req elefantSynthesizeReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid synthesize JSON request"})
			return
		}
		req.Topic = strings.TrimSpace(req.Topic)
		if req.Topic == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "legal topic is required"})
			return
		}

		authorities := req.Authorities
		elefantWarning := ""

		if len(authorities) == 0 && d.elefantClient.IsConfigured() {
			searchCtx, cancelSearch := context.WithTimeout(r.Context(), 25*time.Second)
			found, err := d.elefantClient.SearchSingaporeLaw(searchCtx, req.Topic, 10)
			cancelSearch()
			if err != nil {
				elefantWarning = fmt.Sprintf("%s Synthesizing rules using local Ollama knowledge.", friendlyElefantError(err))
			} else {
				authorities = found
			}
		} else if len(authorities) == 0 && !d.elefantClient.IsConfigured() {
			elefantWarning = "Elefant API key not configured; synthesized rules using local Ollama knowledge."
		}

		modelName := d.defaultModel
		if strings.TrimSpace(req.Model) != "" {
			modelName = strings.TrimSpace(req.Model)
		}

		ollamaClient := llm.NewOllamaClient(d.ollamaURL, modelName)
		eng := reviewer.NewEngine(ollamaClient, 2)

		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()

		rules, err := eng.SynthesizeRules(ctx, req.Topic, authorities)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":       friendlyOllamaError(err, modelName),
				"authorities": authorities,
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"topic":           req.Topic,
			"model_used":      modelName,
			"authorities":     authorities,
			"rules":           rules,
			"elefant_warning": elefantWarning,
		})
	})

	// Native document ingestion (.docx, .pdf, .txt, .md) with strict size & panic guards.
	// Retains original .docx bytes in bounded session store for in-place XML patching on export.
	mux.HandleFunc("POST /api/upload", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		r.Body = http.MaxBytesReader(w, r.Body, parser.MaxUploadBytes+1024*64)

		if err := r.ParseMultipartForm(parser.MaxUploadBytes); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "file is too large or invalid upload (maximum supported size is 20 MB)",
			})
			return
		}

		file, header, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing uploaded file"})
			return
		}
		defer file.Close()

		data, err := io.ReadAll(io.LimitReader(file, parser.MaxUploadBytes+1))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read uploaded file"})
			return
		}

		result, err := parser.ExtractText(header.Filename, data)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}

		docID := ""
		if result.Format == parser.FormatDOCX && d.docxStore != nil {
			docID = d.docxStore.Put(data)
		}

		chunks := reviewer.ChunkContract(result.Text, reviewer.DefaultMaxChunkChars)
		writeJSON(w, http.StatusOK, map[string]any{
			"text":             result.Text,
			"format":           result.Format,
			"filename":         result.Filename,
			"warnings":         result.Warnings,
			"doc_id":           docID,
			"estimated_tokens": reviewer.EstimateTokens(result.Text),
			"estimated_chunks": len(chunks),
		})
	})

	// Format-preserving finalized or redlined document export (.docx, .pdf, .txt)
	mux.HandleFunc("POST /api/export", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		r.Body = http.MaxBytesReader(w, r.Body, 25<<20)

		var opts exporter.DocumentExportOptions
		if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid export JSON request"})
			return
		}

		if strings.EqualFold(strings.TrimPrefix(opts.Format, "."), "docx") && opts.DocID != "" && d.docxStore != nil {
			opts.OriginalDOCX = d.docxStore.Get(opts.DocID)
		}

		data, contentType, ext, err := exporter.ExportDocument(opts)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		base := sanitizeFilename(opts.DocumentTitle)
		if base == "" {
			base = "contract"
		}
		suffix := "finalized"
		if strings.EqualFold(opts.Mode, "redlined") {
			suffix = "redlined"
		}
		downloadName := fmt.Sprintf("%s_%s%s", base, suffix, ext)

		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, downloadName))
		w.Header().Set("X-Export-Filename", downloadName)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})

	// Standard JSON review endpoint (backward-compatible)
	mux.HandleFunc("POST /api/review", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		r.Body = http.MaxBytesReader(w, r.Body, 10<<20)

		req, pb, modelName, statusCode, errMsg := parseAndValidateReviewReq(r, d.defaultPB, d.defaultModel)
		if errMsg != "" {
			writeJSON(w, statusCode, map[string]string{"error": errMsg})
			return
		}

		client := llm.NewOllamaClient(d.ollamaURL, modelName)
		eng := reviewer.NewEngine(client, 2)

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()

		reviewID := strings.TrimSpace(req.ReviewID)
		if reviewID != "" {
			defer d.progress.DeleteLater(reviewID, 30*time.Second)
		}

		report, err := eng.ReviewContractWithOptions(ctx, *pb, req.ContractText, reviewer.ReviewOptions{
			GenerateRedlines: req.GenerateRedlines,
			PartyStance:      req.PartyStance,
			OnProgress: func(p reviewer.ReviewProgress) {
				d.lifecycle.Touch()
				d.progress.Set(reviewID, p)
			},
		})
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": friendlyOllamaError(err, modelName)})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"report":   report,
			"markdown": exporter.ToMarkdown(*pb, *report),
		})
	})

	// SSE streaming review endpoint emitting real-time Pass 1 / Pass 2 progress + instant cancel via r.Context()
	mux.HandleFunc("POST /api/review/stream", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		r.Body = http.MaxBytesReader(w, r.Body, 10<<20)

		req, pb, modelName, statusCode, errMsg := parseAndValidateReviewReq(r, d.defaultPB, d.defaultModel)
		if errMsg != "" {
			writeJSON(w, statusCode, map[string]string{"error": errMsg})
			return
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
			return
		}

		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		var sseMu sync.Mutex
		sendSSE := func(event string, payload any) {
			data, err := json.Marshal(payload)
			if err != nil {
				return
			}
			sseMu.Lock()
			defer sseMu.Unlock()
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(data))
			flusher.Flush()
		}

		client := llm.NewOllamaClient(d.ollamaURL, modelName)
		eng := reviewer.NewEngine(client, 2)

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()

		report, err := eng.ReviewContractWithOptions(ctx, *pb, req.ContractText, reviewer.ReviewOptions{
			GenerateRedlines: req.GenerateRedlines,
			PartyStance:      req.PartyStance,
			OnProgress: func(p reviewer.ReviewProgress) {
				d.lifecycle.Touch()
				sendSSE("progress", p)
			},
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || r.Context().Err() != nil {
				return
			}
			sendSSE("error", map[string]string{"error": friendlyOllamaError(err, modelName)})
			return
		}

		sendSSE("complete", map[string]any{
			"report":   report,
			"markdown": exporter.ToMarkdown(*pb, *report),
		})
	})

	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(web.FaviconICO)
	})

	mux.HandleFunc("GET /icon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(web.IconPNG)
	})

	mux.Handle("GET /icons/", http.FileServer(http.FS(web.IconsFS)))

	mux.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"name":             "Legal Llama",
			"short_name":       "Legal Llama",
			"start_url":        "/",
			"display":          "standalone",
			"background_color": "#0c0f16",
			"theme_color":      "#0c0f16",
			"icons": []map[string]string{
				{"src": "/icons/icon-16.png", "sizes": "16x16", "type": "image/png"},
				{"src": "/icons/icon-32.png", "sizes": "32x32", "type": "image/png"},
				{"src": "/icons/icon-48.png", "sizes": "48x48", "type": "image/png"},
				{"src": "/icons/icon-64.png", "sizes": "64x64", "type": "image/png"},
				{"src": "/icons/icon-128.png", "sizes": "128x128", "type": "image/png"},
				{"src": "/icons/icon-256.png", "sizes": "256x256", "type": "image/png"},
				{"src": "/icons/icon-512.png", "sizes": "512x512", "type": "image/png"},
			},
		})
	})

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		d.lifecycle.Touch()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(web.IndexHTML)
	})

	return mux
}

func parseAndValidateReviewReq(r *http.Request, defaultPB *playbook.Playbook, defaultModel string) (reviewRequest, *playbook.Playbook, string, int, string) {
	var req reviewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return req, nil, "", http.StatusBadRequest, "invalid JSON request body"
	}
	if strings.TrimSpace(req.ContractText) == "" {
		return req, nil, "", http.StatusBadRequest, "contract text is required"
	}

	pb := defaultPB
	if req.Playbook != nil && len(req.Playbook.Rules) > 0 {
		pb = req.Playbook
	}

	enabledCount := 0
	for _, rl := range pb.Rules {
		if rl.Enabled {
			enabledCount++
		}
	}
	if enabledCount == 0 {
		return req, nil, "", http.StatusBadRequest, "no active playbook rules are enabled; open Playbook and enable at least one rule"
	}

	modelName := defaultModel
	if strings.TrimSpace(req.Model) != "" {
		modelName = strings.TrimSpace(req.Model)
	}
	return req, pb, modelName, http.StatusOK, ""
}

func friendlyOllamaError(err error, model string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "connectex") || strings.Contains(lower, "connection refused") || strings.Contains(lower, "ollama unreachable"):
		return "Local Ollama is not running. Start Ollama (run `ollama serve` or open the Ollama app) and click Retry Connection."
	case strings.Contains(lower, "not found") && strings.Contains(lower, "model"):
		return fmt.Sprintf("Model %q is not installed locally. Pull it in PowerShell with: ollama pull %s", model, model)
	case strings.Contains(lower, "done_reason=length") || strings.Contains(lower, "truncated json"):
		return "The local model reached its output token limit. Try disabling a few rules in Playbook or reviewing a shorter excerpt."
	case strings.Contains(lower, "context deadline exceeded"):
		return "Local review timed out. Try a faster local model (e.g. qwen3.5:4b) or disable Redlines for a quick audit pass."
	default:
		return msg
	}
}

func friendlyElefantError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, elefant.ErrNotConfigured) {
		return "Elefant API key is not configured in .env; offline playbooks remain active."
	}
	if errors.Is(err, elefant.ErrRateLimited) {
		return "Elefant Legal rate limit reached. Wait a few seconds and try again; offline playbooks remain active."
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "401") || strings.Contains(lower, "403") || strings.Contains(lower, "unauthorized") {
		return "Elefant API key was rejected (HTTP 401/403). Check ELEFANT_API_KEY in your .env file."
	}
	if strings.Contains(lower, "unreachable") || strings.Contains(lower, "no such host") || strings.Contains(lower, "timeout") {
		return "Elefant Legal is currently unreachable (offline or network blocked). Built-in Singapore playbooks remain 100% functional."
	}
	return err.Error()
}

func launchDesktopWindow(url string) *exec.Cmd {
	profileDir := filepath.Join(os.TempDir(), "legal-llama-webview")
	_ = os.MkdirAll(profileDir, 0755)

	if runtime.GOOS == "windows" {
		edgeCandidates := []string{
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Edge", "Application", "msedge.exe"),
		}
		for _, edge := range edgeCandidates {
			if _, err := os.Stat(edge); err == nil {
				cmd := exec.Command(edge,
					"--app="+url,
					"--window-size=1400,890",
					"--user-data-dir="+profileDir,
					"--no-first-run",
					"--no-default-browser-check",
				)
				if err := cmd.Start(); err == nil {
					return cmd
				}
			}
		}
		cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
		_ = cmd.Start()
		return nil
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", url)
	} else {
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
	return nil
}

func sanitizeFilename(name string) string {
	name = strings.TrimSpace(name)
	if ext := filepath.Ext(name); ext != "" {
		name = strings.TrimSuffix(name, ext)
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == ' ' {
			b.WriteRune(r)
		}
	}
	cleaned := strings.TrimSpace(b.String())
	cleaned = strings.ReplaceAll(cleaned, " ", "_")
	return cleaned
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

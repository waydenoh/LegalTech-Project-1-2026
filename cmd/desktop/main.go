package main

import (
	"context"
	"encoding/json"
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
	"sync/atomic"
	"time"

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
}

func main() {
	ollamaURL := os.Getenv("OLLAMA_URL")
	if ollamaURL == "" {
		ollamaURL = "http://localhost:11434"
	}
	defaultModel := os.Getenv("OLLAMA_MODEL")
	if defaultModel == "" {
		defaultModel = "qwen3.5:4b"
	}

	defaultPB, err := playbook.DefaultPlaybook()
	if err != nil {
		log.Fatalf("failed to load default playbook: %v", err)
	}

	var lastPing atomic.Int64
	lastPing.Store(time.Now().Unix())
	shutdownCh := make(chan struct{}, 1)

	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		lastPing.Store(time.Now().Unix())
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
		select {
		case shutdownCh <- struct{}{}:
		default:
		}
	})

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		lastPing.Store(time.Now().Unix())
		client := llm.NewOllamaClient(ollamaURL, defaultModel)
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		models, err := client.ListModels(ctx)
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":     "ok",
			"ollama_url": ollamaURL,
			"models":     models,
			"ollama_err": errMsg,
		})
	})

	mux.HandleFunc("GET /api/playbook", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, defaultPB)
	})

	// Native document ingestion (.docx, .pdf, .txt, .md) with strict size & panic guards
	mux.HandleFunc("POST /api/upload", func(w http.ResponseWriter, r *http.Request) {
		lastPing.Store(time.Now().Unix())
		r.Body = http.MaxBytesReader(w, r.Body, parser.MaxUploadBytes+1024*64)

		if err := r.ParseMultipartForm(parser.MaxUploadBytes); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "file is too large or invalid multipart upload (max 20 MB)",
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

		writeJSON(w, http.StatusOK, result)
	})

	// Format-preserving finalized or redlined document export (.docx, .pdf, .txt)
	mux.HandleFunc("POST /api/export", func(w http.ResponseWriter, r *http.Request) {
		lastPing.Store(time.Now().Unix())
		r.Body = http.MaxBytesReader(w, r.Body, 25<<20)

		var opts exporter.DocumentExportOptions
		if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid export JSON request"})
			return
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

	mux.HandleFunc("POST /api/review", func(w http.ResponseWriter, r *http.Request) {
		lastPing.Store(time.Now().Unix())
		var req reviewRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON request body"})
			return
		}
		if req.ContractText == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "contract_text is required"})
			return
		}

		pb := defaultPB
		if req.Playbook != nil && len(req.Playbook.Rules) > 0 {
			pb = req.Playbook
		}
		modelName := defaultModel
		if req.Model != "" {
			modelName = req.Model
		}

		client := llm.NewOllamaClient(ollamaURL, modelName)
		eng := reviewer.NewEngine(client, 2)

		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
		defer cancel()

		report, err := eng.ReviewContract(ctx, *pb, req.ContractText, req.GenerateRedlines)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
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

	mux.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"name":             "SG Playbook Reviewer",
			"short_name":       "SG Playbook",
			"start_url":        "/",
			"display":          "standalone",
			"background_color": "#141416",
			"theme_color":      "#141416",
			"icons": []map[string]string{
				{
					"src":   "/icon.png",
					"sizes": "256x256",
					"type":  "image/png",
				},
			},
		})
	})

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		lastPing.Store(time.Now().Unix())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(web.IndexHTML)
	})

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

	// Launch as a standalone Windows desktop window (Edge WebView app mode — no browser tabs, no terminal window)
	cmd := launchDesktopWindow(appURL)
	if cmd != nil {
		go func() {
			_ = cmd.Wait()
			time.Sleep(800 * time.Millisecond)
			if time.Now().Unix()-lastPing.Load() > 2 {
				select {
				case shutdownCh <- struct{}{}:
				default:
				}
			}
		}()
	}

	<-shutdownCh
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func launchDesktopWindow(url string) *exec.Cmd {
	profileDir := filepath.Join(os.TempDir(), "sg-playbook-reviewer-webview")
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
					"--window-size=1380,880",
					"--user-data-dir="+profileDir,
					"--no-first-run",
					"--no-default-browser-check",
				)
				if err := cmd.Start(); err == nil {
					return cmd
				}
			}
		}
		// Fallback to default Windows protocol handler if Edge path differs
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

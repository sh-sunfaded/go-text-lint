// Command go-text-lint detects corrupted characters in Japanese text
// (simplified/traditional Chinese, Hangul, Cyrillic, full-width
// alphanumerics, invisible characters, stray Latin words) and suggests
// fixes, over an HTTP API, an MCP server or the command line.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/sh-sunfaded/go-text-lint/ai"
	"github.com/sh-sunfaded/go-text-lint/internal/service"
	"github.com/sh-sunfaded/go-text-lint/lint"
	"github.com/sh-sunfaded/go-text-lint/mcp"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	log := newLogger(stderr)
	cfg, err := LoadConfig(args, stderr)
	if err != nil {
		if errors.Is(err, errHelp) {
			return 0
		}
		fmt.Fprintln(stderr, "go-text-lint:", err)
		return 2
	}
	if cfg.ShowVersion {
		fmt.Fprintln(stdout, "go-text-lint", Version)
		return 0
	}

	svc, err := NewService(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "go-text-lint:", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch {
	case cfg.Check:
		return runCheck(cfg, svc, stdout, stderr)
	case cfg.MCPStdio:
		srv := mcp.NewServer(svc, mcp.Options{ReadOnly: cfg.MCPReadOnly, Logger: log})
		if err := srv.ServeStdio(ctx, stdin, stdout); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("mcp stdio", "error", err)
			return 1
		}
		return 0
	}
	if err := serve(ctx, cfg, svc, log); err != nil {
		log.Error("server stopped", "error", err)
		return 1
	}
	return 0
}

// NewService wires the lint engine, dictionaries and AI provider from cfg.
func NewService(cfg Config) (*service.Service, error) {
	table, err := lint.LoadDefaultTables()
	if err != nil {
		return nil, fmt.Errorf("built-in tables: %w", err)
	}
	if cfg.SimpTablePath != "" {
		if err := table.Load(cfg.SimpTablePath); err != nil {
			return nil, fmt.Errorf("SIMP_TABLE_PATH: %w", err)
		}
	}
	if cfg.UserDictPath != "" {
		if err := table.LoadUserFile(cfg.UserDictPath); err != nil {
			return nil, fmt.Errorf("USER_DICT_PATH: %w", err)
		}
	}

	provider, err := ai.NewProvider(cfg.AI)
	if err != nil {
		return nil, err
	}
	corrector, err := ai.NewCorrector(provider)
	if err != nil {
		return nil, err
	}
	return &service.Service{
		Linter:       lint.New(table),
		Corrector:    corrector,
		AIName:       ai.ProviderName(provider),
		Version:      Version,
		FileRoot:     cfg.FileRoot,
		MaxFileBytes: cfg.MaxFileBytes,
		MaxTextBytes: int(cfg.MaxBodyBytes),
		UserDictPath: cfg.UserDictPath,
	}, nil
}

func serve(ctx context.Context, cfg Config, svc *service.Service, log *slog.Logger) error {
	gin.SetMode(gin.ReleaseMode)
	if os.Getenv("GIN_MODE") != "" {
		gin.SetMode(os.Getenv("GIN_MODE"))
	}

	var mcpHandler http.Handler
	if cfg.EnableMCP {
		mcpHandler = mcp.NewServer(svc, mcp.Options{
			Token:          cfg.MCPToken,
			AllowedOrigins: cfg.MCPAllowedOrigins,
			ReadOnly:       cfg.MCPReadOnly,
			Logger:         log,
		}).Handler()
	}

	servers := []*http.Server{{
		Addr:              net.JoinHostPort("", cfg.Port),
		Handler:           newRouter(cfg, svc, mcpHandler, log),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      2 * time.Minute, // AI calls can be slow
	}}
	if mcpHandler != nil && cfg.MCPPort != "" {
		mux := http.NewServeMux()
		mux.Handle("/mcp", http.MaxBytesHandler(mcpHandler, cfg.MaxBodyBytes))
		servers = append(servers, &http.Server{
			Addr:              net.JoinHostPort("", cfg.MCPPort),
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
			WriteTimeout:      2 * time.Minute,
		})
	}

	errc := make(chan error, len(servers))
	for _, s := range servers {
		go func(s *http.Server) {
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("%s: %w", s.Addr, err)
			}
		}(s)
	}
	log.Info("go-text-lint started",
		"version", Version,
		"port", cfg.Port,
		"ai_provider", svc.AIName,
		"mcp", cfg.EnableMCP,
		"mcp_port", cfg.MCPPort,
		"file_root", cfg.FileRoot,
		"dict_entries", svc.Linter.Table().Len(),
	)

	var runErr error
	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case runErr = <-errc:
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdownCtx)
	}
	return runErr
}

// runCheck lints files and prints one line per issue. It exits 1 when an
// issue at or above --min-confidence is found, so it can gate CI.
func runCheck(cfg Config, svc *service.Service, stdout, stderr io.Writer) int {
	if len(cfg.CheckPaths) == 0 {
		fmt.Fprintln(stderr, "go-text-lint: --check needs at least one file")
		return 2
	}
	found := 0
	for _, path := range cfg.CheckPaths {
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(stderr, "go-text-lint:", err)
			return 2
		}
		res := svc.Linter.Inspect(string(data), lint.Options{MinConfidence: cfg.CheckMinConfidence})
		for _, is := range res.Issues {
			found++
			fix := string(is.Action)
			switch is.Action {
			case lint.ActionReplace:
				fix = fmt.Sprintf("→ %q", is.Suggested)
			case lint.ActionDelete:
				fix = "→ (delete)"
			}
			fmt.Fprintf(stdout, "%s:%d:%d: %s %q %s (confidence %.2f) %s\n",
				path, is.Line, is.Column, is.Type, is.Original, fix, is.Confidence, is.Message)
		}
	}
	if found > 0 {
		fmt.Fprintf(stderr, "go-text-lint: %d issue(s) found\n", found)
		return 1
	}
	return 0
}

// newLogger logs JSON on Cloud Run (K_SERVICE is set there) or with
// LOG_FORMAT=json, text otherwise.
func newLogger(w io.Writer) *slog.Logger {
	var h slog.Handler
	if os.Getenv("LOG_FORMAT") == "json" || os.Getenv("K_SERVICE") != "" {
		h = slog.NewJSONHandler(w, &slog.HandlerOptions{
			ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
				// Cloud Logging reads "severity" and "message".
				switch a.Key {
				case slog.LevelKey:
					a.Key = "severity"
				case slog.MessageKey:
					a.Key = "message"
				}
				return a
			},
		})
	} else {
		h = slog.NewTextHandler(w, nil)
	}
	l := slog.New(h)
	slog.SetDefault(l)
	return l
}

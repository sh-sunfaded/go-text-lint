package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/sh-sunfaded/go-text-lint/ai"
)

// errHelp is returned for -h / --help.
var errHelp = flag.ErrHelp

// Version is set at build time with -ldflags "-X main.Version=...".
var Version = "0.1.0"

// Config is the whole runtime configuration (12-factor: environment first,
// command-line flags override).
type Config struct {
	Port string

	EnableMCP         bool
	MCPPort           string // "" or "0": only /mcp on the main port
	MCPStdio          bool
	MCPToken          string
	MCPAllowedOrigins []string
	MCPReadOnly       bool

	AdminToken   string
	FileRoot     string
	MaxFileBytes int64
	MaxBodyBytes int64

	SimpTablePath string
	UserDictPath  string

	AI ai.Config

	// Check mode: lint the files in CheckPaths and exit.
	Check              bool
	CheckMinConfidence float64
	CheckPaths         []string

	ShowVersion bool
}

// LoadConfig reads the environment, then parses args (without the program
// name) as flags.
func LoadConfig(args []string, stderr io.Writer) (Config, error) {
	aiCfg, err := ai.ConfigFromEnv()
	if err != nil {
		return Config{}, err
	}
	cfg := Config{
		Port:              envOr("PORT", "8080"),
		EnableMCP:         envBool("ENABLE_MCP"),
		MCPPort:           envOr("MCP_PORT", "8081"),
		MCPToken:          os.Getenv("MCP_TOKEN"),
		MCPAllowedOrigins: splitList(os.Getenv("MCP_ALLOWED_ORIGINS")),
		MCPReadOnly:       envBool("MCP_READ_ONLY"),
		AdminToken:        os.Getenv("ADMIN_TOKEN"),
		FileRoot:          os.Getenv("FILE_ROOT"),
		SimpTablePath:     os.Getenv("SIMP_TABLE_PATH"),
		UserDictPath:      os.Getenv("USER_DICT_PATH"),
		AI:                aiCfg,
	}
	if cfg.MaxFileBytes, err = envInt64("MAX_FILE_BYTES", 1<<20); err != nil {
		return Config{}, err
	}
	if cfg.MaxBodyBytes, err = envInt64("MAX_BODY_BYTES", 1<<20); err != nil {
		return Config{}, err
	}

	fs := flag.NewFlagSet("go-text-lint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage:\n  go-text-lint [flags]                 run the HTTP API server\n  go-text-lint --check [flags] FILE... lint files and exit (1 if issues)\n  go-text-lint --mcp-stdio             run an MCP server on stdin/stdout\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.StringVar(&cfg.Port, "port", cfg.Port, "HTTP port (env PORT)")
	fs.BoolVar(&cfg.EnableMCP, "enable-mcp", cfg.EnableMCP, "serve MCP at /mcp (env ENABLE_MCP)")
	fs.StringVar(&cfg.MCPPort, "mcp-port", cfg.MCPPort, "extra port for the MCP endpoint; 0 = main port only (env MCP_PORT)")
	fs.BoolVar(&cfg.MCPStdio, "mcp-stdio", false, "run an MCP server over stdin/stdout instead of HTTP")
	fs.StringVar(&cfg.FileRoot, "file-root", cfg.FileRoot, "directory /inspect-file may read; empty disables it (env FILE_ROOT)")
	fs.BoolVar(&cfg.Check, "check", false, "lint the given files and exit")
	fs.Float64Var(&cfg.CheckMinConfidence, "min-confidence", 0.7, "with --check: ignore issues below this confidence")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	cfg.CheckPaths = fs.Args()
	if len(cfg.CheckPaths) > 0 && !cfg.Check {
		return Config{}, fmt.Errorf("unexpected arguments %q (did you mean --check?)", cfg.CheckPaths)
	}
	if cfg.MCPPort == "0" || cfg.MCPPort == cfg.Port {
		cfg.MCPPort = ""
	}
	return cfg, nil
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envBool(key string) bool {
	b, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv(key)))
	return b
}

func envInt64(key string, def int64) (int64, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s: invalid value %q", key, v)
	}
	return n, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

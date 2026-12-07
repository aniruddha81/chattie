package config

import (
	"flag"
	"path/filepath"
	"strings"
)

type Config struct {
	Addr           string
	DBPath         string
	WebDir         string
	AllowedOrigins []string
	LLMURL         string
	LLMModel       string
}

func Load() Config {
	addr := flag.String("addr", ":8080", "listen address")
	dbPath := flag.String("db", "chat.db", "sqlite database path")
	webDir := flag.String("web", "web", "static web files directory")
	originFlag := flag.String("allowed-origin", "*", "comma-separated origins allowed for CORS/WebSocket (e.g. https://chat.example.com); \"*\" allows any, fine for LAN-only use")
	llmURL := flag.String("llm-url", "http://127.0.0.1:8081", "OpenAI-compatible LLM server (llama-server, Ollama) for the @ai bot; empty disables it")
	llmModel := flag.String("llm-model", "local", "model name sent to the LLM server (llama-server ignores it; Ollama needs e.g. qwen2.5:1.5b)")
	flag.Parse()

	cfg := Config{
		Addr:           *addr,
		DBPath:         *dbPath,
		WebDir:         *webDir,
		AllowedOrigins: parseOrigins(*originFlag),
		LLMURL:         strings.TrimRight(*llmURL, "/"),
		LLMModel:       *llmModel,
	}

	if abs, err := filepath.Abs(cfg.DBPath); err == nil {
		cfg.DBPath = abs
	}
	if abs, err := filepath.Abs(cfg.WebDir); err == nil {
		cfg.WebDir = abs
	}

	return cfg
}

// parseOrigins splits a comma-separated origin list from the CLI flag,
// trimming whitespace and dropping empty entries.
func parseOrigins(raw string) []string {
	parts := strings.Split(raw, ",")
	origins := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			origins = append(origins, p)
		}
	}
	if len(origins) == 0 {
		return []string{"*"}
	}
	return origins
}

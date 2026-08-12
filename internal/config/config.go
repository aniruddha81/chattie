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
}

func Load() Config {
	addr := flag.String("addr", ":8080", "listen address")
	dbPath := flag.String("db", "chat.db", "sqlite database path")
	webDir := flag.String("web", "web", "static web files directory")
	originFlag := flag.String("allowed-origin", "*", "comma-separated origins allowed for CORS/WebSocket (e.g. https://chat.example.com); \"*\" allows any, fine for LAN-only use")
	flag.Parse()

	cfg := Config{
		Addr:           *addr,
		DBPath:         *dbPath,
		WebDir:         *webDir,
		AllowedOrigins: parseOrigins(*originFlag),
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

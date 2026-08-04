package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"chattie/api"
	"chattie/db"
	"chattie/hub"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	dbPath := flag.String("db", "chat.db", "sqlite database path")
	webDir := flag.String("web", "web", "static web files directory")
	originFlag := flag.String("allowed-origin", "*", "comma-separated origins allowed for CORS/WebSocket (e.g. https://chat.example.com); \"*\" allows any, fine for LAN-only use")
	flag.Parse()

	origins := parseOrigins(*originFlag)

	absDB, err := filepath.Abs(*dbPath)
	if err == nil {
		*dbPath = absDB
	}

	conn, err := db.Open(*dbPath)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer func() {
		if err := db.Checkpoint(conn); err != nil {
			log.Printf("wal checkpoint: %v", err)
		}
		if err := conn.Close(); err != nil {
			log.Printf("db close: %v", err)
		}
	}()

	if err := db.PingWithRetry(conn, 5); err != nil {
		log.Fatalf("database ping: %v", err)
	}

	store := db.NewStore(conn)
	if err := store.EnsureLobby(); err != nil {
		log.Fatalf("lobby setup: %v", err)
	}

	h := hub.New(store)
	go h.Run()

	// Periodically flush WAL so sudden power loss still keeps recent chats,
	// and refresh query-planner stats since this connection stays open for
	// the life of the process.
	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for range t.C {
			if err := store.Checkpoint(); err != nil {
				log.Printf("periodic checkpoint: %v", err)
			}
			if err := store.Optimize(); err != nil {
				log.Printf("periodic optimize: %v", err)
			}
		}
	}()

	mux := http.NewServeMux()

	rest := api.NewREST(store, h)
	rest.Register(mux)

	wsHandler := api.NewWSHandler(store, h, origins)
	mux.Handle("GET /ws", wsHandler)

	webAbs, err := filepath.Abs(*webDir)
	if err == nil {
		*webDir = webAbs
	}
	fileServer := http.FileServer(http.Dir(*webDir))
	mux.Handle("GET /", fileServer)

	server := &http.Server{
		Addr:    *addr,
		Handler: withCORS(mux, origins),
		// Keep header timeout for HTTP, but do NOT set WriteTimeout —
		// a global write timeout kills long-lived WebSocket connections.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("chattie listening on %s (db=%s)", *addr, *dbPath)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("shutting down...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		log.Printf("http shutdown: %v", err)
	}
	h.Stop()
	// give hub a moment to close clients before checkpoint
	time.Sleep(200 * time.Millisecond)

	if err := store.Checkpoint(); err != nil {
		log.Printf("final checkpoint: %v", err)
	}
	log.Println("bye")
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

func allowAnyOrigin(origins []string) bool {
	for _, o := range origins {
		if o == "*" {
			return true
		}
	}
	return false
}

func withCORS(next http.Handler, origins []string) http.Handler {
	anyOrigin := allowAnyOrigin(origins)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch reqOrigin := r.Header.Get("Origin"); {
		case anyOrigin:
			w.Header().Set("Access-Control-Allow-Origin", "*")
		case reqOrigin != "" && slices.Contains(origins, reqOrigin):
			w.Header().Set("Access-Control-Allow-Origin", reqOrigin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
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
	flag.Parse()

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

	// Periodically flush WAL so sudden power loss still keeps recent chats
	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for range t.C {
			if err := store.Checkpoint(); err != nil {
				log.Printf("periodic checkpoint: %v", err)
			}
		}
	}()

	mux := http.NewServeMux()

	rest := api.NewREST(store, h)
	rest.Register(mux)

	wsHandler := api.NewWSHandler(store, h)
	mux.Handle("GET /ws", wsHandler)

	webAbs, err := filepath.Abs(*webDir)
	if err == nil {
		*webDir = webAbs
	}
	fileServer := http.FileServer(http.Dir(*webDir))
	mux.Handle("GET /", fileServer)

	server := &http.Server{
		Addr: *addr,
		Handler: withCORS(mux),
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

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

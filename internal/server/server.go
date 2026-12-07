package server

import (
	"context"
	"log"
	"net/http"
	"slices"
	"time"

	"chattie/internal/ai"
	"chattie/internal/api"
	"chattie/internal/config"
	"chattie/internal/game"
	"chattie/internal/hub"
	"chattie/internal/lights"
	"chattie/internal/repo"
)

type Server struct {
	http *http.Server
	hub  *hub.Hub
	cfg  config.Config
}

func New(cfg config.Config, st repo.Store, h *hub.Hub, lt *lights.Lights, bot *ai.Client, g *game.Game) *Server {
	mux := http.NewServeMux()

	rest := api.NewREST(st, h)
	rest.Register(mux)

	wsHandler := api.NewWSHandler(st, h, cfg.AllowedOrigins, lt, bot, g)
	mux.Handle("GET /ws", wsHandler)
	mux.Handle("GET /game/ws", game.NewHandler(g, st, cfg.AllowedOrigins))

	fileServer := http.FileServer(http.Dir(cfg.WebDir))
	mux.Handle("GET /", fileServer)

	httpServer := &http.Server{
		Addr:    cfg.Addr,
		Handler: withCORS(mux, cfg.AllowedOrigins),
		// Keep header timeout for HTTP, but do NOT set WriteTimeout —
		// a global write timeout kills long-lived WebSocket connections.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	return &Server{http: httpServer, hub: h, cfg: cfg}
}

func (s *Server) Start() {
	go func() {
		log.Printf("chattie listening on %s (db=%s)", s.cfg.Addr, s.cfg.DBPath)
		if err := s.http.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server: %v", err)
		}
	}()
}

// Shutdown gracefully stops the HTTP server and the hub, giving in-flight
// connections a moment to close before the caller checkpoints the database.
func (s *Server) Shutdown() {
	log.Println("shutting down...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := s.http.Shutdown(ctx); err != nil {
		log.Printf("http shutdown: %v", err)
	}
	s.hub.Stop()
	// give hub a moment to close clients before checkpoint
	time.Sleep(200 * time.Millisecond)
}

func withCORS(next http.Handler, origins []string) http.Handler {
	anyOrigin := slices.Contains(origins, "*")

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

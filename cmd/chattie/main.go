package main

import (
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"chattie/internal/config"
	"chattie/internal/hub"
	"chattie/internal/server"
	"chattie/internal/store"
)

func main() {
	cfg := config.Load()

	conn, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer func() {
		if err := store.Checkpoint(conn); err != nil {
			log.Printf("wal checkpoint: %v", err)
		}
		if err := conn.Close(); err != nil {
			log.Printf("db close: %v", err)
		}
	}()

	if err := store.PingWithRetry(conn, 5); err != nil {
		log.Fatalf("database ping: %v", err)
	}

	st := store.NewStore(conn)
	if err := st.EnsureLobby(); err != nil {
		log.Fatalf("lobby setup: %v", err)
	}

	h := hub.New(st)
	go h.Run()

	// Periodically flush WAL so sudden power loss still keeps recent chats,
	// and refresh query-planner stats since this connection stays open for
	// the life of the process.
	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for range t.C {
			if err := st.Checkpoint(); err != nil {
				log.Printf("periodic checkpoint: %v", err)
			}
			if err := st.Optimize(); err != nil {
				log.Printf("periodic optimize: %v", err)
			}
		}
	}()

	srv := server.New(cfg, st, h)
	srv.Start()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	srv.Shutdown()

	if err := st.Checkpoint(); err != nil {
		log.Printf("final checkpoint: %v", err)
	}
	log.Println("bye")
}

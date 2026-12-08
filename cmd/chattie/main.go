package main

import (
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"chattie/internal/ai"
	"chattie/internal/api"
	"chattie/internal/config"
	"chattie/internal/game"
	"chattie/internal/hub"
	"chattie/internal/lights"
	"chattie/internal/model"
	"chattie/internal/server"
	"chattie/internal/store/sqlite"
)

func main() {
	cfg := config.Load()

	conn, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer func() {
		if err := sqlite.Checkpoint(conn); err != nil {
			log.Printf("wal checkpoint: %v", err)
		}
		if err := conn.Close(); err != nil {
			log.Printf("db close: %v", err)
		}
	}()

	if err := sqlite.PingWithRetry(conn, 5); err != nil {
		log.Fatalf("database ping: %v", err)
	}

	st := sqlite.New(conn)
	if err := st.EnsureLobby(); err != nil {
		log.Fatalf("lobby setup: %v", err)
	}

	if err := ensureBotUser(st); err != nil {
		log.Fatalf("bot user: %v", err)
	}

	lt := lights.New()
	defer func() {
		lt.StopRhythm()
		for _, n := range lights.Names {
			_ = lt.Set(n, false) // leave the relays off after stopping
		}
	}()

	var bot *ai.Client
	if cfg.LLMURL != "" {
		bot = &ai.Client{URL: cfg.LLMURL, Model: cfg.LLMModel, Lights: lights.Names, Moods: lights.MoodNames()}
	}

	h := hub.New()
	go h.Run()
	// Every browser follows rhythm beats and game flashes (same message as api's lightsMsg).
	lt.OnChange = func() {
		h.Broadcast(&model.WSMessage{Type: "lights", RoomID: "lobby", SenderID: "system", Content: lt.Status(), SentAt: time.Now().Unix()})
	}

	g := game.New()
	if bot != nil {
		bot.Modes = game.ModeNames()
	}
	wireGame(g, lt, bot, st, h)
	go g.Run()

	// Periodically flush the WAL (power-loss safety) and refresh planner stats.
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

	srv := server.New(cfg, st, h, lt, bot, g)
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

// ensureBotUser creates the user the AI posts as (messages reference users).
func ensureBotUser(st *sqlite.Store) error {
	u, err := st.GetUser(api.BotID)
	if err != nil || u != nil {
		return err
	}
	_, err = st.CreateUser(api.BotID, "Pi AI", time.Now().Unix())
	return err
}

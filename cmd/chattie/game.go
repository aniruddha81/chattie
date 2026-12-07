package main

import (
	"context"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"chattie/internal/ai"
	"chattie/internal/api"
	"chattie/internal/game"
	"chattie/internal/hub"
	"chattie/internal/lights"
	"chattie/internal/model"
	"chattie/internal/store/sqlite"
)

// wireGame connects the arena to the board and to Pi-AI: LEDs flash on
// kills and round wins, and Pi-AI commentates big moments in the game and
// in the chat lobby.
func wireGame(g *game.Game, lt *lights.Lights, bot *ai.Client, st *sqlite.Store, h *hub.Hub) {
	var talking atomic.Bool
	comment := func(event string) {
		// One line at a time: moments that happen while Pi-AI is still talking are skipped, not queued.
		if bot == nil || !talking.CompareAndSwap(false, true) {
			return
		}
		defer talking.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		text, err := bot.Comment(ctx, event)
		if err != nil {
			log.Printf("ai comment: %v", err)
			return
		}
		text, ok := model.SanitizeContent(text)
		if !ok {
			return
		}
		g.Say(text)
		if saved, err := st.SaveMessage("lobby", api.BotID, text, time.Now().Unix()); err == nil {
			h.Broadcast(&model.WSMessage{Type: "message", RoomID: "lobby", SenderID: api.BotID, Content: saved.Content, SentAt: saved.SentAt})
		}
	}

	g.OnKill = func(killer, victim string, streak, ended int) {
		lt.Pulse("red", 250*time.Millisecond)
		switch {
		case ended >= 3:
			comment(fmt.Sprintf("%s just ended %s's %d-kill streak.", killer, victim, ended))
		case streak == 3 || streak == 5 || streak >= 8:
			comment(fmt.Sprintf("%s is on a %d-kill streak after taking out %s.", killer, streak, victim))
		}
	}
	g.OnRoundEnd = func(summary string) {
		lt.Pulse("green", 5*time.Second)
		comment("The round is over. Scores: " + summary + ". Crown the winner and lightly roast whoever died most.")
	}
}

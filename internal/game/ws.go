package game

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"strings"
	"time"

	"chattie/internal/repo"

	"github.com/coder/websocket"
)

// Handler serves /game/ws: one connection per player, identified by their
// chat user id so names match the chat.
type Handler struct {
	g       *Game
	users   repo.UserRepo
	origins []string
}

func NewHandler(g *Game, users repo.UserRepo, origins []string) *Handler {
	return &Handler{g: g, users: users, origins: origins}
}

type hello struct {
	T     string  `json:"t"`
	ID    string  `json:"id"`
	W     float64 `json:"w"`
	H     float64 `json:"h"`
	R     float64 `json:"r"`
	Walls []rect  `json:"walls"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("user_id"))
	u, err := h.users.GetUser(id)
	if err != nil || u == nil {
		http.Error(w, "unknown user", http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: h.origins})
	if err != nil {
		log.Printf("game ws upgrade: %v", err)
		return
	}
	defer conn.CloseNow()

	ctx := r.Context()
	data, _ := json.Marshal(hello{T: "hello", ID: u.ID, W: worldW, H: worldH, R: playerR, Walls: walls})
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		return
	}

	send := make(chan []byte, 8)
	if err := h.g.Join(u.ID, u.DisplayName, send); err != nil {
		conn.Close(websocket.StatusTryAgainLater, err.Error())
		return
	}
	defer func() {
		h.g.Leave(u.ID, send)
		close(send) // the game no longer sends to it (Leave, or a reconnect replaced it), so the writer can exit
	}()

	go func() {
		for data := range send {
			wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Write(wctx, websocket.MessageText, data)
			cancel()
			if err != nil {
				conn.CloseNow()
				return
			}
		}
	}()

	conn.SetReadLimit(256)
	for {
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second) // phones send input at least every 100 ms
		_, msg, err := conn.Read(rctx)
		cancel()
		if err != nil {
			return
		}
		var in Input
		if json.Unmarshal(msg, &in) != nil {
			continue
		}
		h.g.SetInput(u.ID, Input{MX: unit(in.MX), MY: unit(in.MY), AX: unit(in.AX), AY: unit(in.AY), Fire: in.Fire, Dash: in.Dash, Nade: in.Nade})
	}
}

// unit clamps a stick axis from an untrusted phone into -1..1.
func unit(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Max(-1, math.Min(1, v))
}

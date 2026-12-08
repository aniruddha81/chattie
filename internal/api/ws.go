package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"chattie/internal/ai"
	"chattie/internal/game"
	"chattie/internal/hub"
	"chattie/internal/lights"
	"chattie/internal/model"
	"chattie/internal/repo"

	"github.com/coder/websocket"
)

// BotID is the user the AI posts as; main creates it at startup.
const BotID = "PI-AI"

type WSHandler struct {
	store          repo.Store
	hub            *hub.Hub
	originPatterns []string
	lights         *lights.Lights
	bot            *ai.Client // nil when no LLM is configured
	game           *game.Game // nil when the arena game is not running
	aiBusy         atomic.Bool
}

func NewWSHandler(store repo.Store, h *hub.Hub, allowedOrigins []string, lt *lights.Lights, bot *ai.Client, g *game.Game) *WSHandler {
	return &WSHandler{store: store, hub: h, originPatterns: allowedOrigins, lights: lt, bot: bot, game: g}
}

func (h *WSHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	userID := strings.TrimSpace(r.URL.Query().Get("user_id"))
	if userID == "" {
		http.Error(w, "user_id required", http.StatusBadRequest)
		return
	}

	user, err := h.store.GetUser(userID)
	if err != nil || user == nil {
		http.Error(w, "unknown user", http.StatusUnauthorized)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: h.originPatterns,
	})
	if err != nil {
		log.Printf("ws upgrade: %v", err)
		return
	}

	client := hub.NewClient(h.hub, conn, userID)
	h.hub.Register(client)

	// Restore every persisted membership so a server reboot still delivers
	// live messages to all rooms/DMs the user already belongs to.
	if err := h.restoreMemberships(client, userID); err != nil {
		log.Printf("restore memberships for %s: %v", userID, err)
	}

	h.sendSystem(client, "lobby", "connected:"+userID)
	if data, err := json.Marshal(h.lightsMsg()); err == nil {
		client.Send(data)
	}

	go client.WritePump()
	client.ReadPump(h.handleMessage)
}

func (h *WSHandler) restoreMemberships(c *hub.Client, userID string) error {
	now := time.Now().Unix()
	if err := h.store.AddMember("lobby", userID, now); err != nil {
		return err
	}

	rooms, err := h.store.GetUserRooms(userID)
	if err != nil {
		return err
	}

	joined := map[string]bool{"lobby": true}
	h.hub.JoinRoom(c, "lobby")

	for _, room := range rooms {
		if joined[room.ID] {
			continue
		}
		h.hub.JoinRoom(c, room.ID)
		joined[room.ID] = true
	}
	return nil
}

func (h *WSHandler) handleMessage(c *hub.Client, raw []byte) {
	if !c.Allow() {
		// Silently drop: a flooding client shouldn't get an outbound reply
		// for every dropped frame, or the reply itself becomes the flood.
		return
	}

	var msg model.WSMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}

	switch msg.Type {
	case "message":
		h.handleChatMessage(c, &msg)
	case "join_room":
		h.handleJoinRoom(c, &msg)
	case "create_room":
		h.handleCreateRoom(c, &msg)
	case "dm_start":
		h.handleDMStart(c, &msg)
	case "delete_room":
		h.handleDeleteRoom(c, &msg)
	case "ping":
		h.sendSystem(c, "", "pong")
	}
}

func (h *WSHandler) handleChatMessage(c *hub.Client, msg *model.WSMessage) {
	if msg.RoomID == "" {
		return
	}
	content, ok := model.SanitizeContent(msg.Content)
	if !ok {
		return
	}

	member, err := h.store.IsMember(msg.RoomID, c.UserID())
	if err != nil || !member {
		h.sendSystem(c, msg.RoomID, "not a member of this room")
		return
	}

	sentAt := time.Now().Unix()
	saved, err := h.store.SaveMessage(msg.RoomID, c.UserID(), content, sentAt)
	if err != nil {
		log.Printf("save message: %v", err)
		h.sendSystem(c, msg.RoomID, "message_failed")
		return
	}

	out := &model.WSMessage{
		Type:     "message",
		RoomID:   saved.RoomID,
		SenderID: saved.SenderID,
		Content:  saved.Content,
		SentAt:   saved.SentAt,
	}
	h.hub.Broadcast(out)

	if want, ok := h.lights.Command(content); ok {
		h.switchLights(msg.RoomID, want, c.UserID())
	} else if q, ok := aiQuestion(content); ok {
		go h.askAI(msg.RoomID, q)
	}
}

// aiQuestion returns the text after a leading "@ai".
func aiQuestion(content string) (string, bool) {
	if len(content) < 3 || !strings.EqualFold(content[:3], "@ai") {
		return "", false
	}
	rest := content[3:]
	if rest != "" && rest[0] != ' ' && rest[0] != ',' && rest[0] != ':' {
		return "", false // e.g. "@aim", not addressed to the bot
	}
	return strings.TrimSpace(strings.TrimLeft(rest, ",:")), true
}

func (h *WSHandler) askAI(roomID, question string) {
	if h.bot == nil {
		h.note(roomID, "Pi-AI is not enabled on this server.")
		return
	}
	if question == "" {
		h.note(roomID, "Ask Pi-AI something, for example @ai turn on the red light")
		return
	}
	// Obvious requests ("dark", "stop"…) switch the LEDs now instead of after
	// the model's ~5 s; the model then sees the new state and agrees with it.
	if want := ai.RuleFor(question); want != nil {
		h.switchLights(roomID, want, BotID)
	}
	if m := ai.ModeFor(question); m != "" {
		h.setMode(roomID, m)
	}
	ruleMood := ai.MoodFor(question)
	if ruleMood != "" {
		h.playMood(roomID, ruleMood)
	}
	// One question at a time: the Pi's CPU runs the model, parallel requests would only queue there.
	if !h.aiBusy.CompareAndSwap(false, true) {
		h.note(roomID, "Pi-AI is busy answering. Try again in a moment.")
		return
	}
	defer h.aiBusy.Store(false)

	h.note(roomID, "Pi-AI is thinking…")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// Unsaved preview of the reply while it streams; the saved "message" below replaces it.
	stream := func(text string) {
		h.hub.Broadcast(&model.WSMessage{Type: "ai_partial", RoomID: roomID, SenderID: BotID, Content: text, SentAt: time.Now().Unix()})
	}
	a, err := h.bot.Ask(ctx, question, h.lights.Status(), stream)
	if err != nil {
		log.Printf("ai: %v", err)
		h.note(roomID, "Pi-AI is offline right now.")
		return
	}

	reply, ok := model.SanitizeContent(a.Reply)
	if !ok {
		reply = "Done."
	}
	saved, err := h.store.SaveMessage(roomID, BotID, reply, time.Now().Unix())
	if err != nil {
		log.Printf("save ai message: %v", err)
		return
	}
	h.hub.Broadcast(&model.WSMessage{Type: "message", RoomID: roomID, SenderID: BotID, Content: saved.Content, SentAt: saved.SentAt})

	// While a rhythm plays the model just echoes the blinking state; a real light request was a rule and already applied.
	if len(a.Lights) > 0 && a.Mood == "" && !h.lights.Playing() {
		h.switchLights(roomID, a.Lights, BotID)
	}
	if a.Mode != "" {
		h.setMode(roomID, a.Mode)
	}
	if a.Mood != "" && a.Mood != ruleMood {
		h.playMood(roomID, a.Mood)
	}
}

// moodLength caps a rhythm: relays wear out with every click.
const moodLength = 20 * time.Second

func (h *WSHandler) playMood(roomID, mood string) {
	if h.lights.Play(mood, moodLength) {
		h.note(roomID, "Pi-AI is blinking a "+mood+" rhythm on the lights")
	}
}

// switchLights flips the relays, then tells every client (all are in the
// lobby) the new state and posts a note in the room the request came from.
func (h *WSHandler) switchLights(roomID string, want map[string]bool, by string) {
	h.lights.StopRhythm() // a real light change wins over a mood rhythm
	var done []string
	for _, n := range lights.Names {
		on, ok := want[n]
		if !ok || h.lights.Get(n) == on {
			continue // the model often repeats the current state; only report real changes
		}
		if err := h.lights.Set(n, on); err != nil {
			log.Printf("lights: %v", err)
			h.note(roomID, "Could not switch the "+n+" light.")
			continue
		}
		state := "off"
		if on {
			state = "on"
		}
		done = append(done, n+" "+state)
	}
	h.hub.Broadcast(h.lightsMsg())
	if len(done) > 0 {
		if by == BotID {
			by = "Pi-AI"
		}
		h.note(roomID, by+" turned "+strings.Join(done, ", "))
	}
}

// setMode switches the arena game and says so in the room, once per real change.
func (h *WSHandler) setMode(roomID, mode string) {
	if h.game == nil {
		return
	}
	if label, changed := h.game.SetMode(mode, "Pi-AI"); changed {
		h.note(roomID, "Pi-AI switched the arena to "+label+" mode")
	}
}

func (h *WSHandler) lightsMsg() *model.WSMessage {
	return &model.WSMessage{Type: "lights", RoomID: "lobby", SenderID: "system", Content: h.lights.Status(), SentAt: time.Now().Unix()}
}

// note broadcasts an unsaved system line to a room. No ':' in text: the
// client treats the part before the first ':' as a system action.
func (h *WSHandler) note(roomID, text string) {
	h.hub.Broadcast(&model.WSMessage{Type: "system", RoomID: roomID, SenderID: "system", Content: text, SentAt: time.Now().Unix()})
}

func (h *WSHandler) handleJoinRoom(c *hub.Client, msg *model.WSMessage) {
	roomID := strings.TrimSpace(strings.ToUpper(msg.RoomID))
	if roomID == "" {
		return
	}

	room, err := h.store.GetRoom(roomID)
	if err != nil || room == nil {
		h.sendSystem(c, roomID, "room not found")
		return
	}

	now := time.Now().Unix()
	if err := h.store.AddMember(roomID, c.UserID(), now); err != nil {
		log.Printf("add member: %v", err)
		h.sendSystem(c, roomID, "join failed")
		return
	}

	h.hub.JoinRoom(c, roomID)
	h.sendSystem(c, roomID, "joined:"+roomID+":"+room.Name)
}

func (h *WSHandler) handleCreateRoom(c *hub.Client, msg *model.WSMessage) {
	now := time.Now().Unix()
	roomID := model.GenerateRoomID()
	for i := 0; i < 8; i++ {
		existing, err := h.store.GetRoom(roomID)
		if err != nil {
			log.Printf("create room id check: %v", err)
			h.sendSystem(c, "", "create failed")
			return
		}
		if existing == nil {
			break
		}
		roomID = model.GenerateRoomID()
	}

	name, ok := model.SanitizeName(msg.Content)
	if !ok {
		name = "Room " + roomID
	}

	room, err := h.store.CreateRoom(roomID, "group", name, c.UserID(), now)
	if err != nil {
		log.Printf("create room: %v", err)
		h.sendSystem(c, "", "create failed")
		return
	}

	if err := h.store.AddMember(roomID, c.UserID(), now); err != nil {
		log.Printf("add creator membership: %v", err)
	}
	h.hub.JoinRoom(c, roomID)

	h.sendSystem(c, room.ID, "created:"+room.ID+":"+room.Name)
}

func (h *WSHandler) handleDMStart(c *hub.Client, msg *model.WSMessage) {
	targetID := strings.TrimSpace(strings.ToUpper(msg.Content))
	if targetID == "" {
		return
	}
	if targetID == c.UserID() {
		h.sendSystem(c, "", "cannot dm yourself")
		return
	}

	target, err := h.store.GetUser(targetID)
	if err != nil || target == nil {
		h.sendSystem(c, "", "user not found")
		return
	}

	roomID := model.DMRoomID(c.UserID(), targetID)
	room, err := h.store.GetRoom(roomID)
	if err != nil {
		log.Printf("get dm room: %v", err)
		return
	}
	now := time.Now().Unix()

	if room == nil {
		name := c.UserID() + " & " + targetID
		room, err = h.store.CreateRoom(roomID, "dm", name, c.UserID(), now)
		if err != nil {
			log.Printf("create dm room: %v", err)
			h.sendSystem(c, "", "dm failed")
			return
		}
	}

	if err := h.store.AddMember(roomID, c.UserID(), now); err != nil {
		log.Printf("add dm member %s: %v", c.UserID(), err)
	}
	if err := h.store.AddMember(roomID, targetID, now); err != nil {
		log.Printf("add dm member %s: %v", targetID, err)
	}
	h.hub.JoinRoom(c, roomID)
	h.hub.JoinUserToRoom(targetID, roomID)

	h.sendSystem(c, roomID, "dm:"+roomID+":"+targetID)
	h.hub.SendToUser(targetID, &model.WSMessage{
		Type:     "system",
		RoomID:   roomID,
		SenderID: "system",
		Content:  "dm:" + roomID + ":" + c.UserID(),
		SentAt:   time.Now().Unix(),
	})
}

func (h *WSHandler) handleDeleteRoom(c *hub.Client, msg *model.WSMessage) {
	roomID := strings.TrimSpace(msg.RoomID)
	if roomID == "" {
		return
	}

	if code, reason := deleteGroupRoom(h.store, h.hub, roomID, c.UserID()); code != 200 {
		h.sendSystem(c, roomID, reason)
		return
	}
	h.sendSystem(c, roomID, "deleted:"+roomID)
}

func (h *WSHandler) sendSystem(c *hub.Client, roomID, content string) {
	data, err := json.Marshal(&model.WSMessage{
		Type:     "system",
		RoomID:   roomID,
		SenderID: "system",
		Content:  content,
		SentAt:   time.Now().Unix(),
	})
	if err != nil {
		return
	}
	c.Send(data)
}

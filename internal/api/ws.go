package api

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"chattie/internal/hub"
	"chattie/internal/model"
	"chattie/internal/store"

	"github.com/coder/websocket"
)

type WSHandler struct {
	store          *store.Store
	hub            *hub.Hub
	originPatterns []string
}

func NewWSHandler(store *store.Store, h *hub.Hub, allowedOrigins []string) *WSHandler {
	return &WSHandler{store: store, hub: h, originPatterns: allowedOrigins}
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
	content, ok := store.SanitizeContent(msg.Content)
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
	roomID := store.GenerateRoomID()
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
		roomID = store.GenerateRoomID()
	}

	name, ok := store.SanitizeName(msg.Content)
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

	roomID := store.DMRoomID(c.UserID(), targetID)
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

	room, err := h.store.GetRoom(roomID)
	if err != nil || room == nil {
		h.sendSystem(c, roomID, "room not found")
		return
	}
	if room.Type != "group" {
		h.sendSystem(c, roomID, "cannot delete this room type")
		return
	}
	if room.CreatedBy != c.UserID() {
		h.sendSystem(c, roomID, "only creator can delete")
		return
	}

	if err := h.store.DeleteRoom(roomID); err != nil {
		log.Printf("delete room: %v", err)
		h.sendSystem(c, roomID, "delete failed")
		return
	}

	h.hub.RemoveRoom(roomID)
	h.hub.Broadcast(&model.WSMessage{
		Type:    "system",
		RoomID:  roomID,
		Content: "room_deleted",
	})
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

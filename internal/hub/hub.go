package hub

import (
	"encoding/json"
	"log"
	"sync"

	"chattie/internal/model"
)

const outboundBuffer = 256

// Hub owns all connection and room state on a single goroutine (Run).
// Every mutation is a closure posted to cmds and run there in order, so
// the maps below need no locking.
type Hub struct {
	clients map[string]*Client
	rooms   map[string]map[string]*Client

	cmds     chan func()
	done     chan struct{}
	doneOnce sync.Once
}

func New() *Hub {
	return &Hub{
		clients: map[string]*Client{},
		rooms:   map[string]map[string]*Client{},
		cmds:    make(chan func(), 256),
		done:    make(chan struct{}),
	}
}

func (h *Hub) Run() {
	for {
		select {
		case <-h.done:
			for _, c := range h.clients {
				h.dropClient(c)
			}
			return
		case fn := <-h.cmds:
			fn()
		}
	}
}

func (h *Hub) Stop() { h.doneOnce.Do(func() { close(h.done) }) }

// do posts fn to the hub goroutine; a no-op once the hub is stopping.
func (h *Hub) do(fn func()) {
	select {
	case h.cmds <- fn:
	case <-h.done:
	}
}

func (h *Hub) Register(c *Client) {
	select {
	case h.cmds <- func() {
		if old, ok := h.clients[c.userID]; ok && old != c {
			h.dropClient(old)
		}
		h.clients[c.userID] = c
	}:
	case <-h.done:
		c.conn.CloseNow()
	}
}

func (h *Hub) Unregister(c *Client) {
	h.do(func() {
		if cur, ok := h.clients[c.userID]; ok && cur == c {
			h.dropClient(c)
		}
	})
}

func (h *Hub) JoinRoom(c *Client, roomID string)  { h.do(func() { h.joinRoom(c, roomID) }) }
func (h *Hub) LeaveRoom(c *Client, roomID string) { h.do(func() { h.leaveRoom(c, roomID) }) }
func (h *Hub) RemoveRoom(roomID string)           { h.do(func() { h.removeRoomMembers(roomID) }) }

func (h *Hub) JoinUserToRoom(userID, roomID string) {
	h.do(func() {
		if c, ok := h.clients[userID]; ok {
			h.joinRoom(c, roomID)
		}
	})
}

// Broadcast fans a message out to a room. Marshalling happens on the
// caller; a full queue drops the message rather than stalling the sender.
func (h *Hub) Broadcast(msg *model.WSMessage) {
	if msg.RoomID == "" {
		return
	}
	data, err := json.Marshal(msg)
	if err != nil {
		log.Printf("marshal broadcast: %v", err)
		return
	}
	select {
	case h.cmds <- func() { h.fanOut(msg.RoomID, data) }:
	case <-h.done:
	default:
		log.Printf("hub queue full, dropping broadcast for room %s", msg.RoomID)
	}
}

func (h *Hub) SendToUser(userID string, msg *model.WSMessage) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	h.do(func() {
		if c, ok := h.clients[userID]; ok {
			trySend(c, data)
		}
	})
}

// --- state mutators: only ever called on the hub goroutine ---

func (h *Hub) dropClient(c *Client) {
	delete(h.clients, c.userID)
	for roomID := range c.rooms {
		h.removeFromRoom(roomID, c)
	}
	c.rooms = map[string]bool{}
	c.closeSend()
	_ = c.conn.CloseNow()
}

func (h *Hub) joinRoom(c *Client, roomID string) {
	if c.rooms[roomID] {
		return
	}
	c.rooms[roomID] = true
	if h.rooms[roomID] == nil {
		h.rooms[roomID] = map[string]*Client{}
	}
	h.rooms[roomID][c.userID] = c
}

func (h *Hub) leaveRoom(c *Client, roomID string) {
	delete(c.rooms, roomID)
	h.removeFromRoom(roomID, c)
}

func (h *Hub) removeFromRoom(roomID string, c *Client) {
	members := h.rooms[roomID]
	if members == nil {
		return
	}
	delete(members, c.userID)
	if len(members) == 0 {
		delete(h.rooms, roomID)
	}
}

func (h *Hub) removeRoomMembers(roomID string) {
	for _, c := range h.rooms[roomID] {
		delete(c.rooms, roomID)
	}
	delete(h.rooms, roomID)
}

func (h *Hub) fanOut(roomID string, data []byte) {
	for _, c := range h.rooms[roomID] {
		if !trySend(c, data) {
			log.Printf("slow client %s, disconnecting", c.userID)
			go h.Unregister(c)
		}
	}
}

// trySend does a non-blocking write to a client's outbound buffer.
func trySend(c *Client, data []byte) bool {
	select {
	case c.send <- data:
		return true
	default:
		return false
	}
}

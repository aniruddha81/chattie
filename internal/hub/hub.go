package hub

import (
	"encoding/json"
	"log"
	"sync"

	"chattie/internal/model"
	"chattie/internal/store"
)

const outboundBuffer = 256

type joinRequest struct {
	client *Client
	roomID string
}

type leaveRequest struct {
	client *Client
	roomID string
}

type joinUserRequest struct {
	userID string
	roomID string
}

type sendUserRequest struct {
	userID string
	data   []byte
}

type removeRoomRequest struct {
	roomID string
}

type Hub struct {
	store *store.Store

	clients map[string]*Client
	rooms   map[string]map[string]*Client

	register   chan *Client
	unregister chan *Client
	broadcast  chan *model.WSMessage
	join       chan joinRequest
	leave      chan leaveRequest
	removeRoom chan removeRoomRequest
	joinUser   chan joinUserRequest
	sendUser   chan sendUserRequest

	done     chan struct{}
	doneOnce sync.Once
}

func New(store *store.Store) *Hub {
	return &Hub{
		store:      store,
		clients:    make(map[string]*Client),
		rooms:      make(map[string]map[string]*Client),
		register:   make(chan *Client),
		unregister: make(chan *Client),
		broadcast:  make(chan *model.WSMessage, 128),
		join:       make(chan joinRequest, 64),
		leave:      make(chan leaveRequest, 64),
		removeRoom: make(chan removeRoomRequest, 16),
		joinUser:   make(chan joinUserRequest, 64),
		sendUser:   make(chan sendUserRequest, 64),
		done:       make(chan struct{}),
	}
}

func (h *Hub) Run() {
	for {
		select {
		case <-h.done:
			h.closeAllClients()
			return
		case client := <-h.register:
			// Replace stale connection for the same user (browser refresh / reconnect)
			if old, ok := h.clients[client.userID]; ok && old != client {
				h.dropClient(old)
			}
			h.clients[client.userID] = client
		case client := <-h.unregister:
			if cur, ok := h.clients[client.userID]; ok && cur == client {
				h.dropClient(client)
			}
		case req := <-h.join:
			h.joinRoom(req.client, req.roomID)
		case req := <-h.leave:
			h.leaveRoom(req.client, req.roomID)
		case req := <-h.removeRoom:
			h.removeRoomMembers(req.roomID)
		case req := <-h.joinUser:
			if c, ok := h.clients[req.userID]; ok {
				h.joinRoom(c, req.roomID)
			}
		case req := <-h.sendUser:
			if c, ok := h.clients[req.userID]; ok {
				select {
				case c.send <- req.data:
				default:
				}
			}
		case msg := <-h.broadcast:
			h.fanOut(msg)
		}
	}
}

func (h *Hub) dropClient(c *Client) {
	delete(h.clients, c.userID)
	for roomID := range c.rooms {
		h.removeFromRoom(roomID, c)
	}
	c.rooms = make(map[string]bool)
	c.closeSend()
	_ = c.conn.CloseNow()
}

func (h *Hub) closeAllClients() {
	for _, c := range h.clients {
		h.dropClient(c)
	}
}

func (h *Hub) Stop() {
	h.doneOnce.Do(func() { close(h.done) })
}

func (h *Hub) Register(c *Client) {
	select {
	case h.register <- c:
	case <-h.done:
		c.conn.CloseNow()
	}
}

func (h *Hub) Unregister(c *Client) {
	select {
	case h.unregister <- c:
	case <-h.done:
	}
}

func (h *Hub) Broadcast(msg *model.WSMessage) {
	select {
	case h.broadcast <- msg:
	case <-h.done:
	default:
		log.Printf("broadcast channel full, dropping message for room %s", msg.RoomID)
	}
}

func (h *Hub) JoinRoom(c *Client, roomID string) {
	select {
	case h.join <- joinRequest{client: c, roomID: roomID}:
	case <-h.done:
	}
}

func (h *Hub) LeaveRoom(c *Client, roomID string) {
	select {
	case h.leave <- leaveRequest{client: c, roomID: roomID}:
	case <-h.done:
	}
}

func (h *Hub) JoinUserToRoom(userID, roomID string) {
	select {
	case h.joinUser <- joinUserRequest{userID: userID, roomID: roomID}:
	case <-h.done:
	}
}

func (h *Hub) RemoveRoom(roomID string) {
	select {
	case h.removeRoom <- removeRoomRequest{roomID: roomID}:
	case <-h.done:
	}
}

func (h *Hub) joinRoom(c *Client, roomID string) {
	if c.rooms[roomID] {
		return
	}
	c.rooms[roomID] = true
	if _, ok := h.rooms[roomID]; !ok {
		h.rooms[roomID] = make(map[string]*Client)
	}
	h.rooms[roomID][c.userID] = c
}

func (h *Hub) leaveRoom(c *Client, roomID string) {
	delete(c.rooms, roomID)
	h.removeFromRoom(roomID, c)
}

func (h *Hub) removeFromRoom(roomID string, c *Client) {
	if members, ok := h.rooms[roomID]; ok {
		delete(members, c.userID)
		if len(members) == 0 {
			delete(h.rooms, roomID)
		}
	}
}

func (h *Hub) removeRoomMembers(roomID string) {
	members, ok := h.rooms[roomID]
	if !ok {
		return
	}
	for _, c := range members {
		delete(c.rooms, roomID)
	}
	delete(h.rooms, roomID)
}

func (h *Hub) fanOut(msg *model.WSMessage) {
	roomID := msg.RoomID
	if roomID == "" {
		return
	}

	members, ok := h.rooms[roomID]
	if !ok {
		return
	}

	data, err := json.Marshal(msg)
	if err != nil {
		log.Printf("marshal broadcast: %v", err)
		return
	}

	for _, c := range members {
		select {
		case c.send <- data:
		default:
			log.Printf("slow client %s, disconnecting", c.userID)
			go func(cl *Client) { h.Unregister(cl) }(c)
		}
	}
}

func (h *Hub) SendToUser(userID string, msg *model.WSMessage) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	select {
	case h.sendUser <- sendUserRequest{userID: userID, data: data}:
	case <-h.done:
	}
}

func (h *Hub) IsOnline(userID string) bool {
	_, ok := h.clients[userID]
	return ok
}

func (h *Hub) Store() *store.Store {
	return h.store
}

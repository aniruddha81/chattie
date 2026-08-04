package hub

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = (pongWait * 9) / 10
	maxMessageSize = 4096
)

type Client struct {
	hub      *Hub
	conn     *websocket.Conn
	userID   string
	send     chan []byte
	rooms    map[string]bool
	sendOnce sync.Once
}

func NewClient(h *Hub, conn *websocket.Conn, userID string) *Client {
	return &Client{
		hub:    h,
		conn:   conn,
		userID: userID,
		send:   make(chan []byte, outboundBuffer),
		rooms:  make(map[string]bool),
	}
}

func (c *Client) closeSend() {
	c.sendOnce.Do(func() {
		close(c.send)
	})
}

func (c *Client) ReadPump(handle func(*Client, []byte)) {
	defer func() {
		c.hub.Unregister(c)
		c.conn.CloseNow()
	}()

	c.conn.SetReadLimit(maxMessageSize)

	for {
		// coder/websocket has no SetReadDeadline/PongHandler; a per-read
		// timeout that resets on every received frame gives the same
		// "drop idle/dead peers" behavior as the old pongWait deadline.
		ctx, cancel := context.WithTimeout(context.Background(), pongWait)
		_, message, err := c.conn.Read(ctx)
		cancel()
		if err != nil {
			break
		}
		handle(c, message)
	}
}

func (c *Client) WritePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.conn.CloseNow()
	}()

	for {
		select {
		case message, ok := <-c.send:
			ctx, cancel := context.WithTimeout(context.Background(), writeWait)
			if !ok {
				c.conn.Close(websocket.StatusNormalClosure, "")
				cancel()
				return
			}
			err := c.conn.Write(ctx, websocket.MessageText, message)
			cancel()
			if err != nil {
				return
			}
		case <-ticker.C:
			// Ping doubles as the liveness check: coder/websocket resolves
			// it via the concurrent ReadPump observing the pong frame.
			ctx, cancel := context.WithTimeout(context.Background(), writeWait)
			err := c.conn.Ping(ctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (c *Client) UserID() string {
	return c.userID
}

func (c *Client) Send(data []byte) {
	select {
	case c.send <- data:
	default:
	}
}

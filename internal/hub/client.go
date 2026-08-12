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

	// Inbound message budget per client: a small burst allowance that
	// refills steadily, enough for normal chatting but not for a client
	// hammering the hub/DB with a flood of frames.
	rateLimitPerSec = 5.0
	rateLimitBurst  = 15.0
)

type Client struct {
	hub      *Hub
	conn     *websocket.Conn
	userID   string
	send     chan []byte
	rooms    map[string]bool
	sendOnce sync.Once
	limiter  *rateLimiter
}

func NewClient(h *Hub, conn *websocket.Conn, userID string) *Client {
	return &Client{
		hub:     h,
		conn:    conn,
		userID:  userID,
		send:    make(chan []byte, outboundBuffer),
		rooms:   make(map[string]bool),
		limiter: newRateLimiter(rateLimitPerSec, rateLimitBurst),
	}
}

// Allow reports whether the client is still within its inbound message
// budget. ReadPump is the sole reader/caller per client, so no locking
// is needed here.
func (c *Client) Allow() bool {
	return c.limiter.Allow()
}

// rateLimiter is a minimal token bucket: tokens refill continuously at
// refillPerSec up to max, and each Allow() call spends one.
type rateLimiter struct {
	tokens float64
	max    float64
	refill float64
	last   time.Time
}

func newRateLimiter(refillPerSec, max float64) *rateLimiter {
	return &rateLimiter{tokens: max, max: max, refill: refillPerSec, last: time.Now()}
}

func (r *rateLimiter) Allow() bool {
	now := time.Now()
	elapsed := now.Sub(r.last).Seconds()
	r.last = now
	r.tokens += elapsed * r.refill
	if r.tokens > r.max {
		r.tokens = r.max
	}
	if r.tokens < 1 {
		return false
	}
	r.tokens--
	return true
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

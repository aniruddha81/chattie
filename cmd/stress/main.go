// Command stress drives N concurrent WebSocket clients against a running
// chattie server and reports latency/throughput. Built for a Pi 3B (1GB RAM),
// where the interesting failures are memory pressure and SQLite write stalls
// rather than raw CPU.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"chattie/internal/model"

	"github.com/coder/websocket"
)

// drainWait is how long a worker keeps reading after sending its last
// message, so in-flight broadcasts are counted rather than scored as loss.
const drainWait = 3 * time.Second

type config struct {
	host     string
	workers  int
	interval time.Duration
	duration time.Duration
	count    int
	room     string
	size     int
	rampUp   time.Duration
}

// stats is shared by every worker; all access is atomic except latency
// samples, which take a short mutex.
type stats struct {
	sent       atomic.Int64
	recvOwn    atomic.Int64
	recvTotal  atomic.Int64
	errors     atomic.Int64
	reconnects atomic.Int64

	mu      sync.Mutex
	latency []time.Duration
}

func (s *stats) addLatency(d time.Duration) {
	s.mu.Lock()
	s.latency = append(s.latency, d)
	s.mu.Unlock()
}

func (s *stats) snapshotLatency() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]time.Duration, len(s.latency))
	copy(out, s.latency)
	return out
}

func main() {
	cfg := config{}
	flag.StringVar(&cfg.host, "host", "192.168.0.104:8080", "server host:port")
	flag.IntVar(&cfg.workers, "workers", 20, "number of concurrent websocket clients")
	flag.DurationVar(&cfg.interval, "interval", 2*time.Second, "delay between messages per worker")
	flag.DurationVar(&cfg.duration, "duration", 0, "safety cap on total run time (0 = no cap; -count decides when to stop)")
	flag.IntVar(&cfg.count, "count", 20, "messages each worker sends before stopping (0 = unlimited)")
	flag.StringVar(&cfg.room, "room", "lobby", "room to send messages into")
	flag.IntVar(&cfg.size, "size", 80, "approximate message size in bytes")
	flag.DurationVar(&cfg.rampUp, "ramp-up", 100*time.Millisecond, "delay between starting each worker")
	flag.Parse()

	// The server's per-client token bucket refills at 5 msg/sec (see
	// internal/hub/client.go). Anything faster gets silently dropped, which
	// would look like packet loss in the results rather than a real limit.
	if cfg.interval < 200*time.Millisecond {
		log.Printf("WARNING: interval %v exceeds the server's 5 msg/sec per-client "+
			"rate limit; frames will be silently dropped", cfg.interval)
	}

	base := "http://" + cfg.host
	if err := waitForServer(base, 15*time.Second); err != nil {
		log.Fatalf("server not reachable at %s: %v", base, err)
	}
	fmt.Printf("server up at %s\n", base)

	// Register up-front and sequentially: the server runs a single SQLite
	// connection, so parallel registration just queues on the same lock.
	fmt.Printf("registering %d users...\n", cfg.workers)
	users := make([]model.User, 0, cfg.workers)
	for i := 0; i < cfg.workers; i++ {
		u, err := register(base, fmt.Sprintf("stress-%02d", i))
		if err != nil {
			log.Fatalf("register worker %d: %v", i, err)
		}
		users = append(users, u)
	}
	for i, u := range users {
		fmt.Printf("  worker %02d -> %s (%s)\n", i, u.ID, u.DisplayName)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		fmt.Println("\ninterrupted - shutting down workers...")
		cancel()
	}()

	if cfg.duration > 0 {
		go func() {
			select {
			case <-time.After(cfg.duration):
				cancel()
			case <-ctx.Done():
			}
		}()
	}

	st := &stats{}
	start := time.Now()

	go reportProgress(ctx, st, start)

	var wg sync.WaitGroup
	for i, u := range users {
		wg.Add(1)
		go func(idx int, user model.User) {
			defer wg.Done()
			runWorker(ctx, cfg, user, idx, st)
		}(i, u)

		// Stagger connects so N upgrades plus N membership restores don't
		// all hit the single DB connection at once.
		select {
		case <-time.After(cfg.rampUp):
		case <-ctx.Done():
		}
	}

	wg.Wait()
	printReport(cfg, st, time.Since(start))
}

func waitForServer(base string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 3 * time.Second}
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/api/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("health returned %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		time.Sleep(500 * time.Millisecond)
	}
	return lastErr
}

func register(base, displayName string) (model.User, error) {
	// Empty user_id makes the server mint a fresh random 6-char ID and
	// auto-join it to the lobby.
	body, _ := json.Marshal(map[string]string{"display_name": displayName})
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(base+"/api/register", "application/json", bytes.NewReader(body))
	if err != nil {
		return model.User{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return model.User{}, fmt.Errorf("status %d", resp.StatusCode)
	}
	var u model.User
	if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
		return model.User{}, err
	}
	if u.ID == "" {
		return model.User{}, fmt.Errorf("empty user_id in response")
	}
	return u, nil
}

func runWorker(ctx context.Context, cfg config, user model.User, idx int, st *stats) {
	// Carried across reconnects so a dropped connection resumes the worker's
	// remaining quota instead of starting its messages over.
	sentSoFar := 0

	for ctx.Err() == nil {
		n, err := session(ctx, cfg, user, idx, st, sentSoFar)
		sentSoFar += n

		if err == nil {
			// Quota met or context cancelled: this worker is done.
			return
		}
		if ctx.Err() != nil {
			return
		}
		if cfg.count > 0 && sentSoFar >= cfg.count {
			return
		}

		st.errors.Add(1)
		log.Printf("worker %02d (%s): %v - reconnecting (%d/%d sent)",
			idx, user.ID, err, sentSoFar, cfg.count)
		st.reconnects.Add(1)
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return
		}
	}
}

// session holds one websocket connection until the worker's quota is met,
// the connection drops, or ctx is cancelled. It returns how many messages
// this session sent, and a non-nil error only if the connection failed.
func session(ctx context.Context, cfg config, user model.User, idx int, st *stats, alreadySent int) (int, error) {
	url := "ws://" + cfg.host + "/ws?user_id=" + user.ID

	dialCtx, dialCancel := context.WithTimeout(ctx, 15*time.Second)
	conn, resp, err := websocket.Dial(dialCtx, url, nil)
	dialCancel()
	if err != nil {
		if resp != nil {
			return 0, fmt.Errorf("dial: %w (http %d)", err, resp.StatusCode)
		}
		return 0, fmt.Errorf("dial: %w", err)
	}
	defer conn.CloseNow()

	// Server frames are capped at 4096 bytes; give the reader headroom.
	conn.SetReadLimit(1 << 16)

	sessCtx, sessCancel := context.WithCancel(ctx)
	defer sessCancel()

	// pending maps a message body to when we sent it, so the echo that comes
	// back through the hub gives us a true end-to-end round trip.
	var pendMu sync.Mutex
	pending := make(map[string]time.Time)

	readErr := make(chan error, 1)
	go func() {
		for {
			_, data, err := conn.Read(sessCtx)
			if err != nil {
				readErr <- err
				return
			}
			st.recvTotal.Add(1)

			var msg model.WSMessage
			if json.Unmarshal(data, &msg) != nil {
				continue
			}
			if msg.Type != "message" || msg.SenderID != user.ID {
				continue
			}
			pendMu.Lock()
			sentAt, ok := pending[msg.Content]
			if ok {
				delete(pending, msg.Content)
			}
			pendMu.Unlock()
			if ok {
				st.recvOwn.Add(1)
				st.addLatency(time.Since(sentAt))
			}
		}
	}()

	ticker := time.NewTicker(cfg.interval)
	defer ticker.Stop()

	// sent counts this session only; alreadySent carries the quota consumed
	// by earlier sessions after a reconnect.
	sent := 0
	for {
		select {
		case <-sessCtx.Done():
			return sent, nil

		case err := <-readErr:
			if sessCtx.Err() != nil {
				return sent, nil
			}
			return sent, fmt.Errorf("read: %w", err)

		case <-ticker.C:
			seq := alreadySent + sent + 1
			content := payload(user.ID, seq, cfg.size)

			pendMu.Lock()
			pending[content] = time.Now()
			// Bound the map: if the server is dropping or stalling, this
			// would otherwise grow for the whole run.
			if len(pending) > 256 {
				for k := range pending {
					delete(pending, k)
					break
				}
			}
			pendMu.Unlock()

			out, _ := json.Marshal(model.WSMessage{
				Type:    "message",
				RoomID:  cfg.room,
				Content: content,
			})

			writeCtx, writeCancel := context.WithTimeout(sessCtx, 10*time.Second)
			err := conn.Write(writeCtx, websocket.MessageText, out)
			writeCancel()
			if err != nil {
				return sent, fmt.Errorf("write: %w", err)
			}
			sent++
			st.sent.Add(1)

			if cfg.count > 0 && alreadySent+sent >= cfg.count {
				// Quota met. Linger briefly so the final broadcasts still
				// arrive and get counted instead of scoring as loss.
				select {
				case <-time.After(drainWait):
				case <-sessCtx.Done():
				}
				return sent, nil
			}
		}
	}
}

// payload builds a unique, padded message body. Uniqueness matters: it is the
// key used to match the echo back to its send time.
func payload(userID string, seq, size int) string {
	head := fmt.Sprintf("%s#%d@%d ", userID, seq, time.Now().UnixNano())
	if len(head) >= size {
		return head
	}
	pad := make([]byte, size-len(head))
	for i := range pad {
		pad[i] = byte('a' + (i % 26))
	}
	return head + string(pad)
}

func reportProgress(ctx context.Context, st *stats, start time.Time) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			elapsed := time.Since(start).Seconds()
			sent := st.sent.Load()
			fmt.Printf("[%4.0fs] sent=%d echoed=%d recv=%d errors=%d reconnects=%d send_rate=%.1f/s\n",
				elapsed, sent, st.recvOwn.Load(), st.recvTotal.Load(),
				st.errors.Load(), st.reconnects.Load(), float64(sent)/elapsed)
		}
	}
}

func printReport(cfg config, st *stats, elapsed time.Duration) {
	lat := st.snapshotLatency()
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })

	sent := st.sent.Load()
	echoed := st.recvOwn.Load()

	fmt.Println("\n================ STRESS TEST REPORT ================")
	fmt.Printf("target:        %s (room %q)\n", cfg.host, cfg.room)
	fmt.Printf("workers:       %d @ one message per %v\n", cfg.workers, cfg.interval)
	if cfg.count > 0 {
		fmt.Printf("plan:          %d msg/worker = %d expected\n",
			cfg.count, cfg.workers*cfg.count)
	}
	fmt.Printf("duration:      %s\n", elapsed.Round(time.Second))
	fmt.Println("----------------------------------------------------")
	fmt.Printf("messages sent:     %d (%.1f/s aggregate)\n", sent, float64(sent)/elapsed.Seconds())
	if cfg.count > 0 {
		if want := int64(cfg.workers * cfg.count); sent != want {
			fmt.Printf("  ^^ expected %d - %d short (workers died early?)\n", want, want-sent)
		}
	}
	fmt.Printf("own echoed back:   %d\n", echoed)
	fmt.Printf("frames received:   %d (includes other workers' broadcasts)\n", st.recvTotal.Load())
	fmt.Printf("connection errors: %d\n", st.errors.Load())
	fmt.Printf("reconnects:        %d\n", st.reconnects.Load())

	if sent > 0 {
		loss := float64(sent-echoed) / float64(sent) * 100
		fmt.Printf("unechoed:          %.2f%%", loss)
		if loss > 5 {
			fmt.Printf("   <-- investigate (rate limit, drops, or in-flight at exit)")
		}
		fmt.Println()
	}

	if len(lat) > 0 {
		fmt.Println("----------------------------------------------------")
		fmt.Println("round-trip latency (send -> broadcast echo):")
		fmt.Printf("  min    %v\n", lat[0].Round(time.Millisecond))
		fmt.Printf("  p50    %v\n", pct(lat, 50).Round(time.Millisecond))
		fmt.Printf("  p90    %v\n", pct(lat, 90).Round(time.Millisecond))
		fmt.Printf("  p99    %v\n", pct(lat, 99).Round(time.Millisecond))
		fmt.Printf("  max    %v\n", lat[len(lat)-1].Round(time.Millisecond))
	}
	fmt.Println("====================================================")
}

func pct(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := (len(sorted) - 1) * p / 100
	return sorted[idx]
}

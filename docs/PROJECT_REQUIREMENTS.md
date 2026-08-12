# Raspberry Pi 3B Chat Server — Full Project Requirements

**Stack:** Go (backend) + SQLite (storage) + raw HTML/CSS/JS (frontend) + WebSockets (transport)
**Host:** Raspberry Pi 3B (1GB RAM, ARMv7/ARMv8 depending on OS)

---

## 1. Project Goal

A self-hosted, always-on chat server running on a Raspberry Pi 3B. Users open a browser, land on a web page, and are instantly assigned a unique user ID (no signup/login required for MVP). From there they can:

- Chat in a **global lobby**
- Create/join **group rooms** via a room ID
- Start a **direct 1:1 chat thread** with another user via their user ID

All state is persisted in SQLite. No frameworks on the frontend — plain HTML/CSS/JS talking to the server over WebSocket (+ a few REST endpoints for history/lookup).

---

## 2. High-Level Architecture

```
┌─────────────────────────────┐
│         Browser Client        │
│  (HTML/CSS/JS, no framework)  │
│   - WebSocket connection       │
│   - REST calls for history     │
└───────────────┬───────────────┘
                 │ WS + HTTP
┌───────────────▼───────────────┐
│         Go Server (Pi 3B)      │
│                                 │
│  ┌───────────┐  ┌────────────┐ │
│  │ HTTP Mux   │  │  WS Hub    │ │
│  │ (REST API) │  │ (broadcast)│ │
│  └─────┬──────┘  └─────┬──────┘ │
│        │               │        │
│  ┌─────▼───────────────▼─────┐ │
│  │      Core Chat Logic       │ │
│  │ (users, rooms, DMs, msgs)  │ │
│  └─────────────┬───────────────┘│
│                │                 │
│         ┌──────▼──────┐          │
│         │   SQLite DB  │          │
│         └──────────────┘          │
└─────────────────────────────────┘
```

Single Go binary. SQLite file lives on the SD card (or better, a USB SSD if you have one — SD cards wear out under write-heavy SQLite workloads, worth noting for reliability).

---

## 3. Core Features (MVP scope)

### 3.1 Instant identity
- On first page load, client has no ID. It calls `POST /api/register` (or the WS handshake itself creates one).
- Server generates a unique `user_id` (short, human-typeable — e.g. 6-character base36 like `X7K9P2`, not a UUID, since users will manually share it for DMs).
- Server returns `user_id` + optionally an auto-generated display name (e.g. "Guest-X7K9P2"), which the user can rename.
- `user_id` is stored client-side in `localStorage` so refreshing the page doesn't issue a new one — reconnect using the same ID.

### 3.2 Global lobby
- Default room every connected user is a member of (`room_id = "lobby"`).
- Simple broadcast: message in → fan out to all connected clients in that room.

### 3.3 Group rooms
- Any user can click "Create Room" → server generates a `room_id` (short code, e.g. 6 chars).
- Creator becomes a member automatically; server returns the room ID to display/share.
- Other users type/paste that room ID into a "Join Room" box → they're added as members and subscribed to that room's broadcast group.
- Room chat behaves like the lobby but scoped to members only.
- Optional (nice-to-have, not MVP-blocking): room name, list of members, leave-room button.

### 3.4 Direct messages (1:1)
- User enters another user's `user_id` in a "DM" box.
- Server finds/creates a deterministic thread ID from the pair of user IDs (e.g. sort both IDs, concatenate, hash → `dm_<hash>`), so both sides always land on the same thread whether A messages B or B messages A.
- Messages in that thread are only delivered to those two users.

### 3.5 Message history
- On joining a room/DM thread, client calls `GET /api/messages?room_id=...&limit=50` to backfill the last N messages before live updates take over.
- All messages persisted regardless of whether the recipient is online (offline delivery on next connect).

### 3.6 Presence (nice-to-have, not MVP-blocking)
- Track connected/disconnected state per user (in-memory map, not DB — no need to persist this).
- Show a simple "online" dot next to users if you want, or skip entirely for pure minimalism.

---

## 4. Data Model (SQLite)

```sql
-- users table
CREATE TABLE users (
    id TEXT PRIMARY KEY,          -- short generated ID, e.g. "X7K9P2"
    display_name TEXT NOT NULL,
    created_at INTEGER NOT NULL   -- unix timestamp
);

-- rooms table (covers both group rooms and DM threads — unify them)
CREATE TABLE rooms (
    id TEXT PRIMARY KEY,          -- "lobby", generated room code, or "dm_<hash>"
    type TEXT NOT NULL CHECK (type IN ('lobby','group','dm')),
    name TEXT,                    -- nullable for DM threads
    created_by TEXT,              -- user id, nullable for lobby
    created_at INTEGER NOT NULL
);

-- room membership
CREATE TABLE room_members (
    room_id TEXT NOT NULL REFERENCES rooms(id),
    user_id TEXT NOT NULL REFERENCES users(id),
    joined_at INTEGER NOT NULL,
    PRIMARY KEY (room_id, user_id)
);

-- messages
CREATE TABLE messages (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    room_id TEXT NOT NULL REFERENCES rooms(id),
    sender_id TEXT NOT NULL REFERENCES users(id),
    content TEXT NOT NULL,
    sent_at INTEGER NOT NULL
);

CREATE INDEX idx_messages_room_time ON messages(room_id, sent_at);
```

Notes:
- Treating lobby/group/DM as one `rooms` table keeps the broadcast and history logic identical for all three — less code, less to maintain. This is the single biggest simplification decision in this design.
- `PRAGMA journal_mode = WAL;` — set this on startup. WAL mode is significantly friendlier for concurrent reads/writes on SQLite and reduces lock contention under load, important on the Pi's limited I/O.
- `PRAGMA synchronous = NORMAL;` pairs with WAL for a good durability/performance tradeoff on flash storage.

---

## 5. Backend Design (Go)

### 5.1 File structure
```
pi-chat-server/
├── main.go              # entrypoint, HTTP server setup, graceful shutdown
├── db/
│   ├── db.go             # sqlite connection, migrations
│   └── queries.go        # all SQL access (users, rooms, messages)
├── hub/
│   ├── hub.go             # central broadcast hub (map[room_id][]*Client)
│   └── client.go          # per-connection struct, read/write pumps
├── api/
│   ├── rest.go             # REST handlers (register, history, room create/join)
│   └── ws.go               # WebSocket upgrade handler
├── model/
│   └── types.go            # User, Room, Message structs
├── web/
│   ├── index.html
│   ├── style.css
│   └── app.js
├── chat.db                # sqlite file (gitignored)
└── go.mod
```

### 5.2 Key packages (no framework needed)
- `net/http` — REST + serving static files
- `github.com/coder/websocket` (modern, minimal, context-based API) — WS handling
- `github.com/mattn/go-sqlite3` (cgo-based, most mature) or `modernc.org/sqlite` (pure Go, no cgo — **recommended for the Pi** since it avoids cross-compilation cgo headaches when building on your dev machine and deploying to ARM)
- Standard library only otherwise — no Gin/Echo/Fiber, no ORM (raw `database/sql` + hand-written queries, consistent with the "no framework" philosophy you want on the frontend too)

### 5.3 Concurrency model (the core Go pattern)
- One goroutine per client connection: a **read pump** (blocking read from WS) and a **write pump** (drains a per-client outbound channel).
- Central `Hub` struct owns:
  - `clients map[string]*Client` (by user_id)
  - `rooms map[string]map[string]*Client` (room_id → set of clients)
  - `register`, `unregister`, `broadcast` channels
  - A single goroutine running the hub's event loop, `select`-ing on those channels — this avoids needing mutexes on the room membership maps, since only one goroutine ever touches them.
- Broadcasting: hub receives a message on `broadcast`, looks up `rooms[room_id]`, pushes to each client's outbound channel (non-blocking send with a `default: drop or disconnect slow client` to avoid one slow client stalling the whole hub).

This hub pattern is the standard idiomatic Go chat server architecture (the same pattern popularized by the classic Gorilla WebSocket chat example, adapted here to coder/websocket's context-based API) and it maps directly onto worker-pool/fan-out patterns you'll reuse in your distributed scheduler project — same channel-based coordination, smaller scale.

### 5.4 WebSocket message protocol (JSON over WS)
Keep it a single envelope type so client/server parsing stays simple:

```json
{
  "type": "message | join_room | create_room | dm_start | system",
  "room_id": "X7K9P2",
  "sender_id": "AB12CD",
  "content": "hello",
  "sent_at": 1733310000
}
```

- `type: "message"` — chat message, broadcast to room
- `type: "join_room"` — client requests to join a room by ID; server validates, adds membership, sends back a `system` confirmation + triggers history fetch client-side
- `type: "create_room"` — server generates ID, responds with `system` message containing the new `room_id`
- `type: "dm_start"` — client requests thread with another user_id; server computes/creates the deterministic dm room, responds with `room_id`

### 5.5 REST endpoints (for things that don't need to be real-time)
```
POST /api/register           → { user_id, display_name }
GET  /api/messages?room_id=  → [ {sender_id, content, sent_at}, ... ]
GET  /api/rooms/:id/members  → [ user_id, ... ]        (optional)
```
Everything else (sending messages, joining rooms, presence) goes over the WebSocket — no reason to duplicate that over REST.

---

## 6. Frontend Design (raw HTML/CSS/JS)

### 6.1 Structure
- `index.html` — single page, no routing needed. Sections: sidebar (rooms list + DM box + create/join room controls), main chat pane, message input.
- `app.js` — vanilla JS, one `WebSocket` connection, `localStorage` for persisting `user_id` across refreshes, `fetch()` for the REST history calls.
- `style.css` — plain CSS, flexbox layout (sidebar + main pane), no Tailwind/Bootstrap.

### 6.2 Core JS responsibilities
- On load: check `localStorage.getItem('user_id')`. If absent, `POST /api/register`, store it.
- Open WebSocket to `ws://<pi-ip>:PORT/ws?user_id=...`.
- Render incoming messages by appending DOM nodes (no virtual DOM needed at this scale — `document.createElement` + `appendChild` is fine and fast for a chat app).
- Room switching: clicking a room in the sidebar just changes which `room_id` new messages/input are tagged with, and triggers a `GET /api/messages?room_id=` to repaint the message pane.
- "Create Room" button → sends `create_room` WS message → displays the returned room ID prominently (with a copy-to-clipboard button) so the user can share it.
- "Join Room" input → sends `join_room` with the typed ID.
- "DM" input → sends `dm_start` with the typed target user_id.

No build step, no npm — just `<script src="app.js"></script>` in the HTML. Fully matches your minimal/no-framework requirement and is trivially servable as static files directly from the Go binary via `http.FileServer`.

---

## 7. Deployment on the Pi 3B

1. **Cross-compile** from your dev machine (much faster than building on-Pi):
   ```
   GOOS=linux GOARCH=arm GOARM=7 go build -o chatserver .
   ```
   (Use `GOARM=7` for Raspberry Pi OS 32-bit; if running 64-bit Pi OS, use `GOOS=linux GOARCH=arm64`.)
2. **Transfer** binary + `web/` folder to the Pi via `scp`.
3. **Run as a systemd service** so it survives reboots/crashes:
   ```ini
   [Unit]
   Description=Pi Chat Server
   After=network.target

   [Service]
   ExecStart=/home/pi/chatserver/chatserver
   WorkingDirectory=/home/pi/chatserver
   Restart=on-failure
   User=pi

   [Install]
   WantedBy=multi-user.target
   ```
4. **Expose on the LAN**: Pi's local IP + chosen port (e.g. `:8080`), other devices on the same Wi-Fi/LAN open `http://<pi-ip>:8080` in a browser.
5. **Expose beyond LAN (optional)**: Tailscale (easiest, no port forwarding, works well on Pi 3B's limited resources) or a Cloudflare Tunnel if you want it reachable from anywhere without opening router ports.

---

## 8. Resource Considerations Specific to the Pi 3B

- **SQLite over the network filesystem**: keep the `.db` file on local storage (SD or USB), never on a network mount — latency will kill write performance.
- **WAL mode** (mentioned above) matters more on the Pi than on a beefy server, since the 3B's I/O and single eMMC/SD bus is the real bottleneck, not CPU.
- **Connection limits**: the 3B (1GB RAM, 4x ARM Cortex-A53) comfortably handles dozens to low hundreds of concurrent WebSocket connections for a text chat workload — this is nowhere near its ceiling, so no special tuning needed at MVP scale.
- **modernc.org/sqlite vs mattn/go-sqlite3**: the pure-Go driver avoids needing a cgo/ARM cross-compilation toolchain, which is the single most common friction point people hit deploying Go+SQLite to a Pi from a non-ARM dev machine. Strongly recommend starting with it.

---

## 9. Build Order (Suggested Milestones)

1. **Day 1** — Go server skeleton: SQLite schema + migrations, `/api/register`, static file serving for `web/`.
2. **Day 2** — WebSocket hub: connect/disconnect, lobby-only broadcast, message persistence + history endpoint.
3. **Day 3** — Room creation/joining logic (generate IDs, membership table, scoped broadcast).
4. **Day 4** — DM threads (deterministic room ID derivation, same broadcast path as rooms).
5. **Day 5** — Frontend: sidebar, room switching, create/join UI, DM UI, message rendering, `localStorage` identity persistence.
6. **Day 6** — Deploy to Pi: cross-compile, systemd service, test from multiple devices on LAN.
7. **Optional Day 7+** — presence indicators, room member list, rename display name, basic rate limiting per connection (simple token bucket to stop message flooding).

---

## 10. Explicitly Out of Scope for MVP (call these out if you want to add later)

- Authentication/passwords (current design is identity-by-possession-of-ID, fine for a LAN toy/portfolio project, **not** suitable for anything exposed publicly without adding real auth)
- Message encryption in transit (add TLS via a reverse proxy like Caddy if exposing outside LAN — Caddy also gives you free auto-HTTPS with minimal config)
- File/image sharing
- Read receipts, typing indicators
- Horizontal scaling (this is intentionally single-node — matches "minimal" and the Pi's constraints; if you ever want multi-node chat, that's a natural bridge into your distributed scheduler's messaging patterns)

---

This is scoped to be buildable in about a week of evenings, uses nothing but Go's standard library + one WS library + one SQLite driver on the backend, and zero dependencies on the frontend — while still exercising the exact concurrency/networking patterns (goroutines, channels, worker/hub coordination) that carry directly into your distributed scheduler project.

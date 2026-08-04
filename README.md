# Chattie

Self-hosted real-time chat server for LAN use (built for Raspberry Pi 3B). One Go binary, SQLite persistence, and a plain HTML/CSS/JS client — no accounts required.

Open a browser, get a short user ID, and chat in the lobby, group rooms, or DMs.

## Features

- Instant identity — short shareable user IDs (no signup)
- Global lobby for everyone connected
- Create / join group rooms by room code
- Direct 1:1 threads by user ID
- Message history persisted in SQLite
- WebSocket live updates + small REST API for history / profile

## Stack

| Layer    | Tech                                      |
|----------|-------------------------------------------|
| Backend  | Go 1.22+, coder/websocket                 |
| Storage  | SQLite (`modernc.org/sqlite`, pure Go)    |
| Frontend | Vanilla HTML / CSS / JS                   |

## Project layout

```
chattie/
├── main.go          # HTTP server, flags, graceful shutdown
├── api/             # REST + WebSocket handlers
├── hub/             # In-memory broadcast hub
├── db/              # SQLite store & queries
├── model/           # Shared types
├── web/             # Static client (index.html, app.js, style.css)
└── deploy/          # systemd unit for Raspberry Pi
```

## Requirements

- Go **1.22+**
- (Optional) Raspberry Pi 3B on the same LAN for always-on hosting

## Quick start

```bash
git clone <repo-url> chattie
cd chattie
go run .
```

Then open [http://localhost:8080](http://localhost:8080).

### Flags

| Flag              | Default   | Description                                                              |
|-------------------|-----------|---------------------------------------------------------------------------|
| `-addr`           | `:8080`   | Listen address                                                           |
| `-db`             | `chat.db` | SQLite database path                                                     |
| `-web`            | `web`     | Static files directory                                                   |
| `-allowed-origin` | `*`       | Comma-separated origins allowed for CORS/WebSocket; lock down if exposing beyond the LAN |

Example:

```bash
go run . -addr :9000 -db ./data/chat.db -web ./web
```

### Build

```bash
go build -o chattie .
./chattie
```

## API overview

| Method | Path                     | Purpose                          |
|--------|--------------------------|----------------------------------|
| GET    | `/api/health`            | Health check                     |
| POST   | `/api/register`          | Create or resume a user          |
| GET    | `/api/messages`          | Message history (`room_id`, `limit`) |
| GET    | `/api/rooms`             | List rooms for a user            |
| GET    | `/api/rooms/{id}/members`| Room members                     |
| DELETE | `/api/rooms/{id}`        | Delete a room                    |
| PUT    | `/api/profile`           | Update display name              |
| GET    | `/ws`                    | WebSocket (live chat)            |

Static UI is served from `/`.

## Deploy on Raspberry Pi 3B

See [RASPBERRY_PI_3B_DEPLOYMENT.md](./RASPBERRY_PI_3B_DEPLOYMENT.md) for cross-compile, `scp`, and systemd setup.

Short version — cross-compile from your PC:

```bash
# 32-bit Pi OS
GOOS=linux GOARCH=arm GOARM=7 go build -o chattie .

# 64-bit Pi OS
GOOS=linux GOARCH=arm64 go build -o chattie .
```

Copy the binary, `web/`, and `deploy/chattie.service` to the Pi, then enable the systemd unit so it restarts on boot.

## Design notes

- Single process; WAL SQLite with periodic checkpoints (safer on sudden power loss)
- User ID kept in `localStorage` so refresh reconnects as the same person
- CORS is open (`*`) — intended for trusted LAN, not public internet exposure

## Docs

- [Project requirements](./Pi_Chat_Server_Project_Requirements.md)
- [Pi 3B deployment guide](./RASPBERRY_PI_3B_DEPLOYMENT.md)

## License

Private / unlicensed unless otherwise noted.

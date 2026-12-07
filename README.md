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
| Backend  | Go 1.27+, coder/websocket                 |
| Storage  | SQLite (`modernc.org/sqlite`, pure Go)    |
| Frontend | Vanilla HTML / CSS / JS                   |

## Project layout

```
chattie/
├── cmd/
│   └── chattie/         # main package: wiring + graceful shutdown
├── internal/
│   ├── config/          # CLI flags -> Config
│   ├── server/          # HTTP server, CORS, lifecycle
│   ├── api/             # REST + WebSocket handlers
│   ├── hub/             # In-memory broadcast hub
│   ├── store/           # SQLite store & queries
│   └── model/           # Shared types
├── web/                 # Static client (index.html, app.js, style.css)
├── configs/             # systemd unit for Raspberry Pi
└── docs/                # project requirements & deployment guide
```

## Requirements

- Go **1.27+**
- (Optional) Raspberry Pi 3B on the same LAN for always-on hosting

## Quick start

```bash
git clone <repo-url> chattie
cd chattie
go run ./cmd/chattie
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
go run ./cmd/chattie -addr :9000 -db ./data/chat.db -web ./web
```

### Build

```bash
go build -o chattie ./cmd/chattie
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

See [RASPBERRY_PI_3B_DEPLOYMENT.md](./docs/RASPBERRY_PI_3B_DEPLOYMENT.md) for cross-compile, `scp`, and systemd setup.

Short version — cross-compile from your PC:

```bash
# 32-bit Pi OS
GOOS=linux GOARCH=arm GOARM=7 go build -o chattie ./cmd/chattie

# 64-bit Pi OS
GOOS=linux GOARCH=arm64 go build -o chattie ./cmd/chattie
```

Copy the binary, `web/`, and `configs/chattie.service` to the Pi, then enable the systemd unit so it restarts on boot.

## Pi 5: relay lights + offline AI

On the Pi 5, Chattie also switches two LEDs through a 4-channel relay module and runs an offline AI bot (`PI-AI`) on llama.cpp.

In chat (or with the Red / Green buttons in the header):

| Type | Does |
|------|------|
| `/red`, `/green`, `/all` | Toggle a light (`/all`: everything off if any is on, else all on). `/red on` / `/red off` also work |
| `@ai it's too dark here` | AI answers and may switch lights (answers in ~5–9 s) |

### Wiring (Pi powered off, relay jumper JD-VCC/VCC removed)

| Relay module | Pi 5 pin |
|---|---|
| VCC | 1 (3.3 V) |
| JD-VCC | 2 (5 V) |
| GND | 6 |
| IN1 (red) | 11 (GPIO17) |
| IN2 (green) | 13 (GPIO27) |

Each LED: Pi pin 4 (5 V) → relay COM (middle screw) → relay NO → 220 Ω → LED long leg; LED short leg → Pi pin 9 (GND). Wire both COMs together.
The module is active-low; Chattie switches every relay off at start and stop. Without `pinctrl` (e.g. on a PC) light commands only update the UI.

### Deploy

```bash
./scripts/deploy-pi5.sh chpi@192.168.0.107
```

Builds for arm64, copies to `~/chattie`, and installs two systemd **user** services that start at boot:
`llama.service` (llama-server, `~/models/LFM3-1.7B-QAD-Q4_0.gguf`, port 8081, thinking disabled) and `chattie.service` (port 8080).
Logs on the Pi: `journalctl -f _SYSTEMD_USER_UNIT=chattie.service` (or `llama.service`).

## Relay Rumble: multiplayer arena game

Open **Play** in the chat header (or `/game.html`) on a phone, turn it sideways, and play: left thumb moves, right thumb aims and shoots, **Dash** dodges. Laptops: WASD, mouse, Space.

- **Server-authoritative**: phones send only their sticks; the Pi simulates the arena 30 times a second (`internal/game`) and sends every player the full state over `/game/ws`. Measured on the Pi 5 with 10 players: 0.03 ms per update of the 33 ms budget, steady 30 updates/s per phone.
- **Smooth on phones**: other players are drawn ~66 ms in the past between two known states; your own player and bullets are projected forward, so your moves show at once.
- **Rounds**: 3 minutes, 2 s respawn, spawn protection, pickups (health, shotgun, rapid fire), kill streaks, scoreboard between rounds.
- **Board**: every kill flashes the red LED, the round winner lights green for 5 s.
- **Pi-AI**: commentates streaks and round results in the game and the chat; `@ai chaos mode`, `@ai shotguns only`, `@ai one shot kills mode`, `@ai normal mode` switch the rules (Speed rush, Shotguns only, One-shot kills, Chaos).

## Design notes

- Single process; WAL SQLite with periodic checkpoints (safer on sudden power loss)
- User ID kept in `localStorage` so refresh reconnects as the same person
- CORS is open (`*`) — intended for trusted LAN, not public internet exposure

## Docs

- [Project requirements](./docs/PROJECT_REQUIREMENTS.md)
- [Pi 3B deployment guide](./docs/RASPBERRY_PI_3B_DEPLOYMENT.md)

## License

Private / unlicensed unless otherwise noted.

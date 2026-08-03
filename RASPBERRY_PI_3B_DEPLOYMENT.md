# Deploy Chattie on Raspberry Pi 3B

This guide gets the Go chat server running as an always-on LAN service on a **Raspberry Pi 3B** (1GB RAM). Chat history lives in SQLite on disk, so a reboot or crash recovers rooms, DMs, and messages when clients reconnect.

---

## 1. What you need

- Raspberry Pi 3B with Raspberry Pi OS (32-bit or 64-bit)
- Same Wi‑Fi/LAN as the devices that will open the chat page
- A PC (Windows/macOS/Linux) with Go **1.22+** installed (recommended: build on PC, copy binary to Pi)
- SSH access to the Pi (`ssh pi@<pi-ip>`)

Optional but recommended:

- USB SSD / USB stick for the database (SD cards wear faster under SQLite writes)

---

## 2. Decide 32-bit vs 64-bit

On the Pi:

```bash
uname -m
```

| Output   | Build target                         |
|----------|--------------------------------------|
| `armv7l` | `GOOS=linux GOARCH=arm GOARM=7`      |
| `aarch64`| `GOOS=linux GOARCH=arm64`            |

---

## 3. Cross-compile on your PC

From the project root (`chattie-2`):

**32-bit Raspberry Pi OS:**

```bash
GOOS=linux GOARCH=arm GOARM=7 go build -o chattie .
```

**64-bit Raspberry Pi OS:**

```bash
GOOS=linux GOARCH=arm64 go build -o chattie .
```

You should get a single binary named `chattie` (no `.exe`).

Windows PowerShell example (32-bit):

```powershell
$env:GOOS="linux"; $env:GOARCH="arm"; $env:GOARM="7"; go build -o chattie .
```

---

## 4. Copy files to the Pi

On the Pi:

```bash
mkdir -p ~/chattie/web ~/chattie/data
```

From your PC (Git Bash / WSL / macOS / Linux):

```bash
scp chattie pi@<PI_IP>:~/chattie/
scp -r web/* pi@<PI_IP>:~/chattie/web/
scp deploy/chattie.service pi@<PI_IP>:~/chattie/
```

Replace `<PI_IP>` with the Pi’s LAN IP (e.g. `192.168.1.42`). Find it on the Pi with:

```bash
hostname -I
```

---

## 5. First manual run (smoke test)

On the Pi:

```bash
cd ~/chattie
chmod +x chattie
./chattie -addr :8080 -db ./data/chat.db -web ./web
```

From a phone/laptop on the same network open:

```text
http://<PI_IP>:8080
```

You should get a user ID, lobby chat, create/join rooms, and DMs.

Stop with `Ctrl+C`. History is kept in `~/chattie/data/chat.db` (+ WAL files while running).

---

## 6. Install as a systemd service (auto-start + auto-restart)

On the Pi:

```bash
sudo cp ~/chattie/chattie.service /etc/systemd/system/chattie.service
sudo systemctl daemon-reload
sudo systemctl enable chattie
sudo systemctl start chattie
sudo systemctl status chattie
```

Useful commands:

```bash
sudo systemctl restart chattie
sudo systemctl stop chattie
journalctl -u chattie -f
```

`Restart=always` means if the process crashes, systemd brings it back in a few seconds. Clients auto-reconnect and reload rooms + message history from SQLite.

Health check:

```bash
curl http://127.0.0.1:8080/api/health
```

Expected: `{"status":"ok"}`

---

## 7. Firewall (if enabled)

```bash
sudo ufw allow 8080/tcp
sudo ufw status
```

---

## 8. Recommended layout on the Pi

```text
/home/pi/chattie/
├── chattie              # binary
├── web/                 # index.html, style.css, app.js
├── data/
│   └── chat.db          # persistent chat history
└── chattie.service      # copy of unit file (optional)
```

Keep the DB under `data/` (or better, a USB mount). Avoid putting `chat.db` on a network share.

### Optional: put the DB on USB storage

```bash
# example mount — adjust device/path for your stick
sudo mkdir -p /mnt/chattie-data
sudo mount /dev/sda1 /mnt/chattie-data
sudo chown pi:pi /mnt/chattie-data
```

Edit the service `ExecStart` DB path:

```ini
ExecStart=/home/pi/chattie/chattie -addr :8080 -db /mnt/chattie-data/chat.db -web /home/pi/chattie/web
```

Then:

```bash
sudo systemctl daemon-reload
sudo systemctl restart chattie
```

---

## 9. Updating after code changes

On your PC:

```bash
GOOS=linux GOARCH=arm GOARM=7 go build -o chattie .
scp chattie pi@<PI_IP>:~/chattie/
scp -r web/* pi@<PI_IP>:~/chattie/web/
```

On the Pi:

```bash
sudo systemctl restart chattie
```

The database file is left alone — chats survive upgrades.

---

## 10. Backup / restore chat history

Backup (while service is running is usually fine with WAL; stop for a cold copy if you prefer):

```bash
sudo systemctl stop chattie
cp ~/chattie/data/chat.db ~/chattie/data/chat.db.bak
# also copy chat.db-wal / chat.db-shm if present
sudo systemctl start chattie
```

Or with SQLite online backup when `sqlite3` is installed:

```bash
sqlite3 ~/chattie/data/chat.db ".backup '/home/pi/chattie/data/chat-backup.db'"
```

Restore:

```bash
sudo systemctl stop chattie
cp ~/chattie/data/chat.db.bak ~/chattie/data/chat.db
rm -f ~/chattie/data/chat.db-wal ~/chattie/data/chat.db-shm
sudo systemctl start chattie
```

---

## 11. How recovery works after reboot / crash

1. All users, rooms, memberships, and messages are written to SQLite immediately.
2. WAL mode + periodic checkpoint + checkpoint on graceful stop reduce loss on power cut.
3. systemd restarts the process automatically.
4. Browsers keep `user_id` in `localStorage` and reconnect with exponential backoff.
5. On each WebSocket connect, the server reloads that user’s room memberships from the DB and re-subscribes them for live delivery.
6. The client reloads the room list and the last 50 messages for the active room.

Users keep the same IDs and see their previous chats after the Pi comes back.

---

## 12. Access from outside the LAN (optional)

Do **not** expose port 8080 raw to the public internet without auth/TLS.

Safer options:

- **Tailscale** on the Pi + phones/laptops (simplest for a home Pi)
- **Cloudflare Tunnel** or reverse proxy (Caddy/nginx) with HTTPS if you need a public URL

---

## 13. Troubleshooting

| Symptom | Check |
|---------|--------|
| Page won’t load | `sudo systemctl status chattie`, `hostname -I`, firewall |
| `bind: address already in use` | Another process on 8080: `sudo ss -ltnp \| grep 8080` |
| Chats empty after reboot | Confirm `-db` path in the unit file; ensure `data/` is writable by `pi` |
| WS disconnects often | Prefer wired Ethernet or stronger Wi‑Fi; check `journalctl -u chattie -f` |
| High SD wear / slow writes | Move DB to USB SSD |

Logs:

```bash
journalctl -u chattie -n 100 --no-pager
```

---

## 14. Quick reference

```bash
# build (PC, 32-bit Pi)
GOOS=linux GOARCH=arm GOARM=7 go build -o chattie .

# install / start (Pi)
sudo systemctl enable --now chattie

# open in browser
http://<PI_IP>:8080
```

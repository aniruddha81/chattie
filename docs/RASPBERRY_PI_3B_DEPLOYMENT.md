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
GOOS=linux GOARCH=arm GOARM=7 go build -o chattie ./cmd/chattie
```

**64-bit Raspberry Pi OS:**

```bash
GOOS=linux GOARCH=arm64 go build -o chattie ./cmd/chattie
```

You should get a single binary named `chattie` (no `.exe`).

Windows PowerShell example (32-bit):

```powershell
$env:GOOS="linux"; $env:GOARCH="arm"; $env:GOARM="7"; go build -o chattie ./cmd/chattie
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
scp configs/chattie.service pi@<PI_IP>:~/chattie/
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
GOOS=linux GOARCH=arm GOARM=7 go build -o chattie ./cmd/chattie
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
| --- | --- |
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

## 14. Standalone Wi‑Fi hotspot (no router needed)

The Pi 3B+'s onboard wireless chip can broadcast its own access point, so phones/laptops connect straight to the Pi with no internet or external router involved. The Pi only has one radio, so while it's hosting the hotspot it can't also use Wi‑Fi to reach another network — that's expected for a fully offline chat room.

### Option A — `nmcli` (recommended on current Raspberry Pi OS / Bookworm+)

Raspberry Pi OS ships with NetworkManager by default, which can create an AP in one command:

```bash
sudo nmcli device wifi hotspot ifname wlan0 ssid Chattie password "yourpassword123"
```

This brings up `wlan0` as an AP, starts DHCP for connecting clients, and gives the Pi a stable address on that network (usually `10.42.0.1`). Check it:

```bash
nmcli connection show
ip addr show wlan0
```

Clients join the `Chattie` SSID and browse to `http://10.42.0.1:8080`.

To make the hotspot start automatically on boot:

```bash
sudo nmcli connection modify Hotspot connection.autoconnect yes
```

(The connection created by the command above is usually named `Hotspot` — confirm with `nmcli connection show`.)

To go back to normal Wi‑Fi client mode later:

```bash
sudo nmcli connection down Hotspot
sudo nmcli device connect wlan0
```

### Option B — manual `hostapd` + `dnsmasq` (older Raspberry Pi OS / more control)

Use this if NetworkManager isn't installed (older Bullseye images using `dhcpcd`).

```bash
sudo apt update
sudo apt install -y hostapd dnsmasq
sudo systemctl unmask hostapd
```

**Static IP on `wlan0`** — edit `/etc/dhcpcd.conf`, append:

```text
interface wlan0
    static ip_address=192.168.4.1/24
    nohook wpa_supplicant
```

**DHCP range** — edit `/etc/dnsmasq.conf` (back up the original first):

```text
interface=wlan0
dhcp-range=192.168.4.2,192.168.4.20,255.255.255.0,24h
```

**Access point config** — create `/etc/hostapd/hostapd.conf`:

```text
interface=wlan0
driver=nl80211
ssid=Chattie
hw_mode=g
channel=7
wmm_enabled=0
macaddr_acl=0
auth_algs=1
ignore_broadcast_ssid=0
wpa=2
wpa_passphrase=yourpassword123
wpa_key_mgmt=WPA-PSK
wpa_pairwise=TKIP
rsn_pairwise=CCMP
```

Point hostapd at that config in `/etc/default/hostapd`:

```text
DAEMON_CONF="/etc/hostapd/hostapd.conf"
```

Enable and start both services:

```bash
sudo systemctl enable hostapd dnsmasq
sudo systemctl restart dhcpcd
sudo systemctl start hostapd
sudo systemctl start dnsmasq
```

Reboot to confirm it comes up clean:

```bash
sudo reboot
```

Clients join `Chattie` and browse to `http://192.168.4.1:8080`.

### Firewall note

If `ufw` is enabled (see §7), make sure port 8080 is allowed on the AP subnet too — the same rule (`sudo ufw allow 8080/tcp`) covers it since it's not interface-specific by default.

### Troubleshooting the hotspot

| Symptom | Check |
| --- | --- |
| SSID doesn't show up | `sudo systemctl status hostapd` (Option B) or `nmcli device status` (Option A) |
| Clients connect but can't reach `chattie` | Confirm `chattie` is bound to `0.0.0.0:8080`, not `127.0.0.1` |
| No IP handed out to clients | `sudo systemctl status dnsmasq`, check `/etc/dnsmasq.conf` interface name matches `wlan0` |
| Works after manual start, not after reboot | Confirm services are `enable`d, not just `start`ed |

---

## 15. Load testing

`cmd/stress` opens N real WebSocket connections, sends a fixed number of messages per connection, and reports round-trip latency. Run it **from your PC**, not the Pi.

```bash
# defaults: 20 workers x 20 messages, one per 2s, against 192.168.0.104:8080
./scripts/run-stress.sh

# heavier run
WORKERS=100 COUNT=50 ./scripts/run-stress.sh

# different host
./scripts/run-stress.sh 192.168.1.42:8080
```

The wrapper prints the plan and waits for Enter, so you can start `htop` on the Pi first. Env vars: `WORKERS`, `COUNT`, `INTERVAL`, `ROOM`, `SIZE`, `HOST`.

PowerShell has no `VAR=x cmd` prefix — call the binary directly there:

```bash
go run ./cmd/stress -host 192.168.0.104:8080 -workers 100 -count 50 -interval 2s
```

Each worker registers its own user, so the server mints a distinct random ID per connection. IDs are **not** derived from client IP — all N workers can run from one machine.

### Fan-out is the real load

Every message goes to all members of the room, so N workers in one room produce **N² deliveries** — the `sent` figure understates the work by a factor of N. 100 workers × 50 messages = 5,000 sends but ~500,000 delivered frames. The same users spread across several rooms is far lighter; one busy room is the worst case.

### Measured results (Pi 3B+, wired Ethernet, DB on SD card)

100 workers × 50 messages in the lobby: 5,000 sent, 489,570 frames delivered, **zero loss and zero reconnects**, but latency degraded badly — p50 41ms, p90 2.6s, p99 6.7s. At p90 the echo arrived after the next message had already been sent.

Throughput held at roughly **4,400 outbound frames/sec**. The Pi falls behind on delivery well before it fails on correctness, so treat ~100 users in a single room as the practical ceiling, and expect worse over Wi-Fi than wired.

### Two gotchas

- **Rate limit.** Each client is capped at 5 msg/sec and excess frames are dropped *silently* (`rateLimitPerSec` in `internal/hub/client.go`). Below `-interval 200ms` you are measuring the limiter, not the Pi. The tool warns you.
- **RAM not dropping afterwards is normal.** Go returns freed heap to the OS lazily, SQLite pages sit in reclaimable cache, and dead connections linger until the 60s read timeout. Check `free -h` a couple of minutes later and read the **`available`** column, not `used`. A real leak shows as RSS climbing across *repeated* runs and never settling.

In `htop`, watch the **swap bar** rather than CPU — on 1GB, swapping to the SD card is what collapses latency.

---

## 16. Quick reference

```bash
# build (PC, 32-bit Pi)
GOOS=linux GOARCH=arm GOARM=7 go build -o chattie ./cmd/chattie

# install / start (Pi)
sudo systemctl enable --now chattie

# open in browser
http://<PI_IP>:8080

# standalone hotspot (no router needed)
sudo nmcli device wifi hotspot ifname wlan0 ssid Chattie password "yourpassword123"
# then open http://10.42.0.1:8080

# load test (from PC, with htop running on the Pi)
WORKERS=100 COUNT=50 ./scripts/run-stress.sh
```

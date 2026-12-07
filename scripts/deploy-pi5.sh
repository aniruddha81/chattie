#!/usr/bin/env bash
# Build Chattie for the Pi 5, copy it over SSH and (re)start the user services.
# Usage: ./scripts/deploy-pi5.sh [user@host]   (default chpi@192.168.0.107)
set -euo pipefail
HOST=${1:-chpi@192.168.0.107}
cd "$(dirname "$0")/.."

GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -buildvcs=false -o build/chattie-arm64 ./cmd/chattie

ssh "$HOST" 'mkdir -p ~/chattie/data ~/.config/systemd/user'
scp -q build/chattie-arm64 "$HOST:chattie/chattie.new"
scp -q -r web "$HOST:chattie/"
scp -q configs/pi5/chattie.service configs/pi5/llama.service "$HOST:.config/systemd/user/"

ssh "$HOST" 'set -e
mv ~/chattie/chattie.new ~/chattie/chattie && chmod +x ~/chattie/chattie
loginctl enable-linger "$USER" || echo "WARN: run once on the Pi: sudo loginctl enable-linger $USER  (start at boot without login)"
systemctl --user daemon-reload
systemctl --user enable llama chattie
systemctl --user restart llama chattie
sleep 2
systemctl --user --no-pager status chattie | head -5
echo "Open: http://$(hostname -I | cut -d" " -f1):8080"'

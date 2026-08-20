#!/usr/bin/env bash
# Runs the chattie stress test from your laptop against the Pi.
#
# Default plan: 20 workers x 20 messages, one message per 2s = 400 messages.
# Watch htop on the Pi while this runs.
#
#   ./scripts/run-stress.sh                      # defaults below
#   ./scripts/run-stress.sh 192.168.0.104:8080   # different host
#   WORKERS=100 COUNT=50 ./scripts/run-stress.sh # heavier run

set -euo pipefail

HOST="${1:-${HOST:-192.168.0.104:8080}}"
WORKERS="${WORKERS:-20}"
COUNT="${COUNT:-20}"
INTERVAL="${INTERVAL:-2s}"
ROOM="${ROOM:-lobby}"
SIZE="${SIZE:-80}"

cd "$(dirname "$0")/.."

TOTAL=$((WORKERS * COUNT))

echo "=========================================="
echo " chattie stress test"
echo "=========================================="
echo " target      : $HOST"
echo " workers     : $WORKERS websocket connections"
echo " per worker  : $COUNT messages, one per $INTERVAL"
echo " total       : $TOTAL messages"
echo " room        : $ROOM"
echo
echo " Each worker also RECEIVES every other worker's"
echo " messages, so the Pi will fan out about"
echo " $((TOTAL * WORKERS)) frames in total."
echo "=========================================="
echo
echo "Start htop on the Pi now, then press Enter (Ctrl-C to abort)."
read -r

exec go run ./cmd/stress \
    -host "$HOST" \
    -workers "$WORKERS" \
    -count "$COUNT" \
    -interval "$INTERVAL" \
    -room "$ROOM" \
    -size "$SIZE"

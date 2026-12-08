#!/usr/bin/env bash
# Run once ON THE PI as root. Takes effect at the next boot (nothing changes on the live network now):
#   - never joins any Wi-Fi network (profiles are kept, just not auto-connected)
#   - wlan0 broadcasts the open hotspot "chpi-hotspot"  -> players open http://10.42.0.1:8080
#   - eth0 hands a laptop an IP over a direct cable      -> ssh chpi@10.42.1.1
# chattie + llama already start at boot (systemd user services + linger, see deploy-pi5.sh).
#
#   sudo bash pi-offline-setup.sh        # set up
#   sudo bash pi-offline-setup.sh undo   # back to normal Wi-Fi / router Ethernet
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }

on=no; off=yes
[ "${1:-}" = undo ] && { on=yes; off=no; }

# Wi-Fi client profiles (every wireless profile except the hotspot)
nmcli -t -f NAME,TYPE connection show | while IFS=: read -r name type; do
  # if, not &&: a false && chain as the loop's last command trips set -e
  if [ "$type" = 802-11-wireless ] && [ "$name" != chpi-hotspot ]; then
    nmcli connection modify "$name" connection.autoconnect "$on"
  fi
done
nmcli connection modify "Wired connection 1" connection.autoconnect "$on"

# 2.4 GHz so every phone can see it; fixed IP so the URL never changes
nmcli connection modify chpi-hotspot connection.autoconnect "$off" connection.autoconnect-priority 100 \
  802-11-wireless.band bg ipv4.method shared ipv4.addresses 10.42.0.1/24

# shortcut: eth0 runs a DHCP server, so don't plug this Pi into a router while set up; use "undo" first
nmcli connection show eth-laptop >/dev/null 2>&1 ||
  nmcli connection add type ethernet ifname eth0 con-name eth-laptop ipv4.method shared \
    ipv4.addresses 10.42.1.1/24 ipv6.method ignore
nmcli connection modify eth-laptop connection.autoconnect "$off" connection.autoconnect-priority 100

nmcli -f NAME,AUTOCONNECT,AUTOCONNECT-PRIORITY connection show | cat  # cat: no pager under ssh -t
echo "Done (${1:-setup}). Reboot to apply: sudo reboot"

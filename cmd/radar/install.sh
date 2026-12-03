#!/usr/bin/env bash
# install.sh: the radar (cmd/radar: an HLK-LD2410C on a Raspberry Pi's UART) on this machine, from its release; nothing
# is built here. Separate from Nina's persona (her Docker image) and from the kiosk (acasa ha-ui/kiosk): the radar is
# one machine's own part.
#
#   curl -fsSL https://github.com/nina-ai-dev/fsttm-live/releases/latest/download/radar-install.sh | bash
#   bash radar-install.sh [radar-v0.1.0] [-- RADAR FLAGS...]
#
# It puts the binary for this machine at ~/bin/radar and a user unit, nina-radar.service, that runs it at boot with
# RADAR_FLAGS (default: pero's, the radar half behind the screen with plastic in front: its mount's clutter taken out,
# the screen's lock lifted when someone comes, never darkened by it, no Home Assistant). Change them in
# ~/.config/systemd/user/nina-radar.service and `systemctl --user restart nina-radar`. Again to update.
#
# The UART must be the radar's: no serial console on it (/boot/firmware/cmdline.txt without console=serial0,...),
# enable_uart=1 in config.txt, and the user in the dialout group.
set -euo pipefail
REPO=nina-ai-dev/fsttm-live
TAG=; FLAGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --) shift; FLAGS=("$@"); break ;;
    radar-v*) TAG=$1 ;;
    *) echo "install.sh: unknown argument $1 (a tag radar-v…, then -- and the radar's flags)" >&2; exit 2 ;;
  esac
  shift
done
[ ${#FLAGS[@]} -gt 0 ] || FLAGS=(-dev /dev/serial0 -still-min 60 -near-cm 40 -anywhere -hass none -off 0)
case "$(uname -m)" in aarch64|arm64) ARCH=arm64 ;; x86_64) ARCH=amd64 ;; *) echo "no radar build for $(uname -m)" >&2; exit 1 ;; esac
if [ -z "$TAG" ]; then
  TAG=$(curl -fsSL "https://api.github.com/repos/$REPO/releases?per_page=30" | grep -o '"tag_name": *"radar-v[^"]*"' | head -1 | sed 's/.*"\(radar-v[^"]*\)"/\1/')
  [ -n "$TAG" ] || { echo "no radar release found at $REPO" >&2; exit 1; }
fi
mkdir -p "$HOME/bin" "$HOME/.config/systemd/user"
tmp=$(mktemp)
curl -fsSL -o "$tmp" "https://github.com/$REPO/releases/download/$TAG/radar-linux-$ARCH"
install -m 755 "$tmp" "$HOME/bin/radar"; rm -f "$tmp"
echo "radar $TAG ($ARCH) at ~/bin/radar"
UNIT=$HOME/.config/systemd/user/nina-radar.service
systemctl --user disable nina-radar >/dev/null 2>&1 || true   # an older unit linked from a checkout: not written through
rm -f "$UNIT"
cat > "$UNIT" <<EOF
# nina-radar: the LD2410C mmWave radar on this machine's UART (fsttm-live cmd/radar, $TAG): who is in front of the
# screen. Installed by radar-install.sh; its flags: ~/bin/radar -h.
[Unit]
Description=Nina's radar: presence in front of the screen (LD2410C)
After=graphical-session.target

[Service]
Environment=XDG_RUNTIME_DIR=/run/user/$(id -u) WAYLAND_DISPLAY=wayland-0
ExecStart=%h/bin/radar ${FLAGS[*]}
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
EOF
systemctl --user daemon-reload
systemctl --user enable nina-radar >/dev/null 2>&1 || true
systemctl --user restart nina-radar
sleep 2
echo "nina-radar: $(systemctl --user is-active nina-radar)"
id -nG | grep -qw dialout || echo "note: $(id -un) is not in the dialout group: sudo usermod -aG dialout $(id -un), then log in again" >&2
grep -q 'console=serial0' /boot/firmware/cmdline.txt 2>/dev/null && echo "note: a serial console is on serial0 (cmdline.txt): the radar's UART is not free" >&2
true

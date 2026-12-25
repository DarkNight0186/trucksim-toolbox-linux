#!/bin/sh
# Installs for the current user only; no root needed. Uninstall with: ./install.sh --uninstall
set -e
cd "$(dirname "$0")"
N=trucksim-toolbox-linux
BIN="$HOME/.local/bin"; DATA="${XDG_DATA_HOME:-$HOME/.local/share}"; CONFIG="${XDG_CONFIG_HOME:-$HOME/.config}"; APPS="$DATA/applications"; ICONS="$DATA/icons/hicolor"
# The running copy saves the logbook before it ends.
RAN=; if pkill -u "$(id -u)" -f "^$BIN/$N( run|\$)" 2>/dev/null; then RAN=1; echo "Stopped the running copy."; sleep 1; fi
if [ "$1" = "--uninstall" ]; then
  if [ -x "$BIN/$N" ]; then "$BIN/$N" remove || true; fi
  rm -f "$BIN/$N" "$APPS/$N.desktop" "$ICONS/scalable/apps/$N.svg" "$ICONS/256x256/apps/$N.png" "$CONFIG/autostart/$N.desktop"
  echo "Removed. Your logbook stays in $DATA/$N"
  exit 0
fi
SRC=$N; [ -f "$SRC" ] || SRC=dist/$N
mkdir -p "$BIN" "$APPS" "$ICONS/scalable/apps" "$ICONS/256x256/apps"
install -m 644 icons/$N.svg "$ICONS/scalable/apps/"
install -m 644 icons/$N.png "$ICONS/256x256/apps/"
install -m 755 "$SRC" "$BIN/$N.new"
mv "$BIN/$N.new" "$BIN/$N"
cat > "$APPS/$N.desktop" <<D
[Desktop Entry]
Type=Application
Name=TruckSim Toolbox
GenericName=Truck simulator logbook and mod check
Comment=Records your deliveries in ETS2 and ATS and finds the mod behind a crash
Icon=$N
Keywords=ETS2;ATS;Euro Truck Simulator;American Truck Simulator;Logbook;Mods;Crash;
Exec="$BIN/$N"
Terminal=false
StartupWMClass=$N
Categories=Game;Utility;
D
touch "$ICONS" # lets the desktop notice the new icon
CODE=0; "$BIN/$N" setup 2>/dev/null || CODE=$?
[ $CODE = 3 ] && echo "No game found yet. The program searches for your games when you start it."
if [ -n "$RAN" ] && [ -f "$CONFIG/autostart/$N.desktop" ]; then setsid "$BIN/$N" run --background >/dev/null 2>&1 < /dev/null & echo "Recording again in the background."; fi
echo
echo "Start TruckSim Toolbox from the application menu, or with: $BIN/$N"

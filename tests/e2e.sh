#!/bin/bash
# Plays a delivery with a stand-in game and the real plugin in a throwaway home. e2e.sh [seconds]
# It clears the plugin's files in /dev/shm, so close the real game first.
# KEEP=1 leaves the program running and prints its home, to look at the page.
cd "$(dirname "$0")"; HERE=$PWD; B=$HERE/../dist/trucksim-toolbox-linux; T=$(mktemp -d); export HOME=$T; unset XDG_DATA_HOME XDG_CONFIG_HOME
g++ -std=c++17 -w -fsyntax-only -I../plugin/scs-telemetry/inc -I../plugin/scs_sdk/include -I../plugin/scs-telemetry/compat layout.cpp || exit 1
S=$HOME/.local/share/Steam; G="$S/steamapps/common/Euro Truck Simulator 2"; D="$HOME/.local/share/Euro Truck Simulator 2"
mkdir -p "$G/bin/linux_x64" "$D/mod" "$D/profiles/4A6F" $HOME/.steam $S/config; ln -s $S $HOME/.steam/root
g++ -std=c++17 -w -I../plugin/scs_sdk/include fakegame.cpp -ldl -o "$G/bin/linux_x64/eurotrucks2" || exit 1
python3 $HERE/mods.py "$D" "$G" || exit 1
fail() { echo "FAILED: $1"; cat $T/log; kill $P 2>/dev/null; exit 1; }
rm -f /dev/shm/TSGPS*
$B setup || fail setup
$B run --page > $T/log 2>&1 & P=$!
api() { curl -s -X "$1" -H 'X-Local: 1' "http://127.0.0.1:31388/api/$2"; }
has() { api GET "$1" | python3 -c "import json,sys; d=json.load(sys.stdin); sys.exit(0 if ($2) else 1)" || { api GET "$1" | head -c 3000; echo; fail "$3"; }; }
sleep 1.5
SECONDS_TO_PLAY=${1:-12}
(cd "$G/bin/linux_x64"; exec ./eurotrucks2 $SECONDS_TO_PLAY crash > $T/game.log 2>&1) & sleep 5; touch "$D/game.log.txt"
has state "d['game']['key']=='ets2' and d['game']['data']" "the game was not noticed"
has logbook "d['jobs'][0]['status']=='open' and d['current']" "the job was not noticed"
wait %2 2>/dev/null; sleep 6
has logbook "len(d['jobs'])==1 and d['jobs'][0]['status']=='delivered' and d['jobs'][0]['revenue']==24800 and sum(c['amount'] for c in d['jobs'][0]['costs'])==592 and d['jobs'][0]['truck']=='Scania S' and d['jobs'][0]['cargo']=='Käse'" "the delivery is wrong"
has logbook "len(d['stops'])==1 and 195 < d['stops'][0]['litres'] < 201 and d['stops'][0]['country']=='Germany' and d['stops'][0]['price']==1.709 and d['jobs'][0]['fuelPaid'] > 0" "the fuel stop is wrong"
has logbook "0.8 < d['jobs'][0]['fuelUsed'] < 3 and 2 < d['jobs'][0]['fuelKm'] < 6" "the measured fuel is wrong"
has state "'Volvo' in d['crashed']" "the crash was not noticed"
has check "d['result']['level']=='likely' and 'Volvo' in d['result']['headline']" "the check is wrong"
[ "$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:31388/api/state)" = 403 ] || fail "a request without the header was answered"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H 'Host: evil.example' http://127.0.0.1:31388/)" = 404 ] || fail "another host name was answered"
api POST export > /dev/null; ls $HOME/truck-logbook-*.csv > /dev/null || fail "no export"
[ -n "$KEEP" ] && { echo "HOME=$T PID=$P"; exit 0; }
kill $P; wait $P 2>/dev/null
# The second session is played without the program and caught up afterwards.
(cd "$G/bin/linux_x64"; INCOME=9000 ./eurotrucks2 4 > $T/game.log 2>&1)
$B run --page >> $T/log 2>&1 & P=$!; sleep 2.5
has logbook "len(d['jobs'])==2 and d['jobs'][1]['status']=='delivered' and d['jobs'][1]['game']=='ets2'" "the missed session was not added"
kill $P; wait $P 2>/dev/null
# After a restart the same job comes back from an older save: it must not count twice.
(cd "$G/bin/linux_x64"; INCOME=9000 ./eurotrucks2 4 > $T/game.log 2>&1)
$B run --page >> $T/log 2>&1 & P=$!; sleep 2.5
has logbook "len(d['jobs'])==2 and len(d['jobs'][1]['costs'])==2" "a repeated delivery counts twice"
kill $P; wait $P 2>/dev/null; rm -rf $T; echo "all good"

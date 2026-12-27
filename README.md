# TruckSim Toolbox for Linux

![Logo](icons/trucksim-toolbox-linux.png)

Two tools for Euro Truck Simulator 2 and American Truck Simulator in one program:

- **Logbook** records every delivery by itself: route, cargo, pay, tolls, fines, ferries, fuel, damage and profit. It works with the
  native Linux version of the games.
- **Mod check** reads the game's log after a crash, names the mod that the evidence points to, and says in plain words what the
  messages mean.

Unofficial and not made by SCS Software. Everything stays on your PC.

**Status:** first version, tested with a stand-in game that drives the real plugin. It has not been tried with the real games yet, and
the crash check has only seen logs written for its tests. Reports are welcome, best with the text of **Copy report**.

![Logbook](docs/logbook.png)

![Mod check](docs/modcheck.png)

The pictures show made-up data.

## Install and uninstall

**Install or update**

```sh
curl -fsSL https://github.com/DarkNight0186/trucksim-toolbox-linux/releases/latest/download/get.sh | sh
```

**Uninstall**

```sh
curl -fsSL https://github.com/DarkNight0186/trucksim-toolbox-linux/releases/latest/download/get.sh | sh -s -- --uninstall
```

No root is needed. Uninstalling keeps your logbook in `~/.local/share/trucksim-toolbox-linux`.

It shares its game plugin with [Truck Simulator Telemetry for TruckSim GPS on Linux](https://github.com/DarkNight0186/trucksim-gps-linux).
Both can run at the same time. If that program is installed, its plugin is used and never replaced.

## Logbook

Start **TruckSim Toolbox**, start the game, accept the notice about SDK features, and take a job.

- Deliveries of the last game session are added even if you open the program afterwards. The plugin forgets them when the game starts
  again, so turn on **Start recording when I log in** on the Setup page to miss nothing.
- **Fuel:** the game reports how much you filled up, but not what you paid. The program finds the country of the pump from the truck's
  position and reads its price from the game's files and from your active mods. When the game saves, it compares your bank balance with
  the save before: if the money that is gone fits the price of that country or of a close neighbour, that is what you paid. If neither
  is known, the price from the Setup page counts. Fuel can only be measured while the program runs, and quick jobs cost you none.
- Tolls, fines and ferries without a job are listed separately. You can delete single entries.
- When you load an older save, a delivery that it has not seen yet goes back to "on the road", so nothing counts twice.
- Bus jobs are recorded, but their route may be missing.

The logbook is `~/.local/share/trucksim-toolbox-linux/logbook.json`, with a daily copy next to it. **Export as CSV** writes to your downloads.

## Mod check

It runs by itself after a crash, or with **Check again**. It only reads; it never changes mods, profiles or saves.

1. It reads `game.log.txt` and decides whether the game was closed, crashed or was killed.
2. It opens every active mod: folders, zip files and HashFS archives (versions 1 and 2), from the mod folder and the Steam Workshop.
3. It links error messages to mods by the files they name. Errors right before the end count far more than early ones.
4. It adds mods made for another game version, missing and damaged ones, and lists the files that several mods change.

The result is evidence, not proof. If the log names no cause, it says so and explains how to find the mod by halves.
To manage your load order, try [Easy SCSModManager](https://github.com/Switch-Bros/easy-scsmodmanager).

`trucksim-toolbox-linux check` prints the result in a terminal, and `trucksim-toolbox-linux fuel` what is known about fuel prices.

## The window

The window needs GTK 4 and WebKitGTK 6 (`webkitgtk-6.0`). Without them the same page opens in your browser. Only this PC can open it, at
http://127.0.0.1:31388.

Flatpak Steam keeps `/dev/shm` to itself. If the game runs but nothing is recorded, try (untested):
`flatpak override --user --device=shm com.valvesoftware.Steam`

## Build

`./build.sh`, then `./install.sh`. The needed packages are listed in `build.sh`. Tests: `cd app && go test .` and `tests/e2e.sh`.

## Licence

GPL-3.0, see `LICENSE`. The plugin in `plugin/` has its own licence. Details are in `THIRD-PARTY.txt`.
The borders in `app/borders.json` are made from [Natural Earth](https://www.naturalearthdata.com) (public domain) with `tools/borders.py`. The HashFS formats were learned from [TruckLib.HashFs](https://github.com/sk-zk/TruckLib.HashFs).

#!/bin/sh
# Builds the game plugins, the window and the program into dist/.
# Needs Go, a C and C++ compiler, the development files of GTK 4 and WebKitGTK 6, and for Proton clang + mingw-w64.
set -e
cd "$(dirname "$0")"
VERSION="${VERSION:-0.2.0}"
./plugin/build.sh "$PWD/app/plugins"
mkdir -p app/window
${CC:-gcc} -O2 -Wall -Wno-unused-parameter window/window.c -o app/window/window $(pkg-config --cflags --libs gtk4 webkitgtk-6.0 gio-unix-2.0) -s
cd app
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o ../dist/trucksim-toolbox-linux .
echo "built dist/trucksim-toolbox-linux"

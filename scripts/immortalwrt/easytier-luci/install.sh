#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")"
sha256sum -c checksums
ucode -c -o /dev/null easytier.uc
ucode -e 'json(require("fs").readfile("menu.json"));'
chmod 700 configctl
./configctl read >/dev/null
base=/usr/lib/easytier-mini
view=/www/luci-static/resources/view/easytier-mini-v2.js
controller=/usr/share/ucode/luci/controller/admin/easytier.uc
menu=/usr/share/luci/menu.d/luci-app-easytier-mini.json
for path in "$base/configctl" "$view" "$controller" "$menu"; do
    [ ! -e "$path" ] && [ ! -L "$path" ] || exit 1
done
mkdir -p "$base"
trap 'rm -f "$menu" "$view" "$controller" "$base/configctl"' EXIT
cp configctl "$base/configctl"
cp easytier.uc "$controller"
cp easytier-mini.js "$view"
chmod 644 "$controller" "$view"
"$base/configctl" read >/dev/null
cp menu.json "$menu"
chmod 644 "$menu"
trap - EXIT
echo EASYTIER_LUCI_READY
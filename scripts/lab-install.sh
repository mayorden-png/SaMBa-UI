#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
set -eu
umask 077
here=$(cd "$(dirname "$0")" && pwd -P)
tmp=$(mktemp -d /tmp/samba-ui-lab.XXXXXX)
export SAMBA_UI_ENTWARE=$tmp/opt
export SAMBA_UI_TRUSTED_KEY="$(cat "$here/release.pub")"
prefix="$SAMBA_UI_ENTWARE"
ui="$prefix/lib/homeserver-ui"
data="$prefix/var/homeserver-ui/private"
init="$prefix/etc/init.d/S99homeserver-ui"
trap 'if [ -x "$init" ]; then sh "$init" stop;fi;case "$tmp" in /tmp/samba-ui-lab.??????) rm -rf -- "$tmp";;esac' EXIT
cd "$here"
sh -n install.sh
if sh install.sh lab-install </dev/null >/dev/null 2>&1;then exit 2;fi
[ ! -d "$ui" ]
echo MISSING_ENTWARE_OK
mkdir -p "$prefix/bin" "$prefix/etc/init.d" "$tmp/lab/MEDIA/docs"
echo '#!/bin/sh' > "$prefix/bin/opkg"
chmod 700 "$prefix/bin/opkg"
echo "keep" > "$tmp/lab/MEDIA/docs/keep"
printf '[global]\n    guest ok = no\n' > "$tmp/lab/smb.conf"
printf '{"Port":17563,"Data":"%s","Media":"%s/lab/MEDIA","Config":"%s/lab/smb.conf"}\n' "$data" "$tmp" "$tmp" | sh install.sh lab-install
sh "$init" status
first=$(sha256sum "$data/admin.json" "$data/ssh.pem" "$tmp/lab/smb.conf" "$tmp/lab/MEDIA/docs/keep" "$data/profile.json")
sh install.sh lab-install </dev/null
test "$first" = "$(sha256sum "$data/admin.json" "$data/ssh.pem" "$tmp/lab/smb.conf" "$tmp/lab/MEDIA/docs/keep" "$data/profile.json")"
echo REINSTALL_OK
sh "$init" stop
sh "$init" start
sh "$init" status
echo AUTOSTART_ENTRY_OK
sh install.sh lab-remove
test -f "$data/profile.json"
test -f "$data/admin.json"
test ! -f "$init"
test ! -f "$ui/active/panel"
test "$first" = "$(sha256sum "$data/admin.json" "$data/ssh.pem" "$tmp/lab/smb.conf" "$tmp/lab/MEDIA/docs/keep" "$data/profile.json")"
echo SAFE_REMOVE_OK

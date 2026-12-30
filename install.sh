#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
set -eu
umask 077
export PATH=/opt/bin:/opt/sbin:/bin:/sbin:/usr/bin:/usr/sbin
fail(){ printf '%s\n' "$*" >&2; exit 1; }
ent=${SAMBA_UI_ENTWARE:-/opt}
base="$ent/lib/homeserver-ui"
data="$ent/var/homeserver-ui/private"
init="$ent/etc/init.d/S99homeserver-ui"
pkg="$(cd "$(dirname "$0")" && pwd -P)"
action=${1:-install}
arch="$(uname -m)"
case "$arch" in
 aarch64|arm64) arch=arm64;;
 armv7*) arch=arm;;
 x86_64) arch=amd64;;
 mipsel|mipsle) arch=mipsle;;
 mips|mips32*) arch=mips;;
 *) fail "Нет сборки для $arch";;
esac
[ "$(uname -s)" = Linux ] || fail "Нужен Linux"
[ "$(id -u)" = 0 ] || fail "Для Entware нужен администратор SSH"
[ "$ent" = /opt ] || { [ "$action" = lab-install ] || [ "$action" = lab-remove ] || fail "Неверный префикс"; case "$ent" in /tmp/samba-ui-lab.*/opt) :;; *) fail "Только временный стенд";;esac; }
case "$ent" in *[!a-zA-Z0-9._/-]*|*..*) fail "Недопустимый путь";;esac
[ -x "$ent/bin/opkg" ] || fail "Нужна Entware. В веб-интерфейсе установите компонент поддержки открытых пакетов и настройте Entware на уже подключённом томе. Убедитесь, что появляется /opt/bin/opkg. Подробнее: INSTALL.md."
[ -d "$ent/etc/init.d" ] || fail "Entware не готова"
for path in "$base" "$data" "$init" "$ent/var/homeserver-ui" "$ent/lib" "$ent/var" "$base/active" "$base/previous";do [ ! -L "$path" ]||fail "Недопустимая ссылка";done
check_owned(){ [ -f "$base/managed" ] && [ "$(cat "$base/managed")" = homeserver-v1 ] || fail "Обнаружена чужая установка. См. MIGRATION.md."; }
case "$action" in
 remove|lab-remove)
  check_owned
  if [ -f "$init" ];then
   grep -q '^# homeserver-service-v1$' "$init" || fail "Обнаружен сторонний сценарий"
   sh "$init" stop
   rm -f "$init"
  fi
  for slot in active previous;do
   for name in panel source.zip release.json release.sig;do rm -f "$base/$slot/$name";done
   rmdir "$base/$slot" 2>/dev/null || :
  done
  rm -f "$base/supervisor" "$base/managed"
  echo "Программа удалена. Профиль, копии, пользователи и данные сохранены."
  exit 0;;
 install|lab-install) :;;
 *) fail "install.sh [install|remove]";;
esac
if [ "$action" = lab-install ];then
 [ "$ent" != /opt ]||fail "Стенд требует изолированный префикс"
else
 [ "$ent" = /opt ] || fail "Нужна Entware"

fi
cd "$pkg"
for file in "panel-linux-$arch" source.zip release.json release.sig;do [ -f "$file" ] && [ ! -L "$file" ] || fail "Не найден $file";done
key=${SAMBA_UI_TRUSTED_KEY:-}
if [ -f "$data/release.pub" ];then key="$(cat "$data/release.pub")";fi
[ -n "$key" ]||fail "Задайте доверенный публичный ключ SAMBA_UI_TRUSTED_KEY из независимого источника"
bytes=$(wc -c < "panel-linux-$arch")
src=$(wc -c < source.zip)
free=$(df -Pk "$ent" | awk 'END{ print $4 }')
case "$free" in ""|*[!0-9]*) fail "Свободное место определить не удалось";;esac
[ "$free" -ge $(( (3*bytes+3*src)/1024+65536 )) ]||fail "Недостаточно места для двух сборок, исходников и страховки"
[ -x "$pkg/panel-linux-$arch" ]||fail "Установите флаг исполнения для проверенного файла панели"
# Bootstrap trust: before invoking this script, verify the signature of
# SHA256SUMS on a trusted PC. The panel double-checks the signed manifest.
"$pkg/panel-linux-$arch" -verify-dir "$pkg" "$key"
if [ "$action" = install ];then
 need_tool(){
  case "$1" in
   smbd) [ -x /opt/sbin/smbd ];;
   testparm|tdbbackup) [ -x "/opt/bin/$1" ];;
   *) [ -x "/opt/bin/$1" ] || [ -x "/opt/sbin/$1" ];;
  esac
 }
 missing=""
 for util in smbd smbpasswd testparm pdbedit tdbbackup;do
  need_tool "$util" || missing="$missing $util"
 done
 if ! need_tool smbcontrol;then
  [ -r /proc/self/status ] && [ -r /proc/self/cmdline ] && [ -L /proc/self/exe ] || fail "Без smbcontrol нужен доступ к сведениям о процессе smbd в /proc"
  echo "smbcontrol отсутствует. Панель проверит smbd и применит настройки через SIGHUP."
 fi
 if [ -n "$missing" ];then
  echo "Отсутствуют:$missing"
  [ -x /opt/sbin/smbd ] || fail "Требуется уже настроенная Samba4. См. INSTALL.md."
  for util in $missing;do
   need_tool "$util" && continue
   pkgname=$(/opt/bin/opkg search "*/$util" | awk -v file="/$util" 'index($0,file) && $1 ~ /^(samba4-|tdb-)[a-z0-9.+-]+$/ {print $1}' | sort -u)
   case "$pkgname" in ""|*[!a-z0-9.+-]*) fail "Нет однозначной зависимости $util, см. INSTALL.md";;esac
   printf 'Установить %s для %s и его зависимости через opkg? [y/N] ' "$pkgname" "$util"
   read -r answer && [ "$answer" = y ] || fail "Установка отменена"
   /opt/bin/opkg install "$pkgname"
   need_tool "$util" || fail "Нет $util после установки"
  done
 fi

fi
if [ -e "$init" ];then check_owned;grep -q '^# homeserver-service-v1$' "$init"||fail "Конфликт автозапуска";fi
if [ -d "$base" ];then check_owned;fi
for child in "$base" "$data";do [ ! -d "$child" ]||[ "$(stat -c '%u:%a' "$child")" = 0:700 ]||fail "Нужен закрытый каталог панели";done
mkdir -p "$base" "$data"
printf '%s\n' homeserver-v1 > "$base/managed"
if [ -f "$data/profile.json" ];then
 echo "Повторная установка. Сохраняю профиль, HTTPS и учётную запись."
 "$pkg/panel-linux-$arch" -preflight "$data"
else
 [ ! -e "$data/admin.json" ]||fail "Есть незавершённый профиль. См. RECOVERY.md."
 if [ "$action" = lab-install ];then printf lab > "$data/lab"; "$pkg/panel-linux-$arch" -lab-wizard "$data"
 else "$pkg/panel-linux-$arch" -wizard "$data";fi
fi
if [ ! -f "$data/public-repo" ] && [ -n "${SAMBA_UI_REPO:-}" ];then printf "%s" "$SAMBA_UI_REPO" > "$data/public-repo";fi
if [ ! -f "$data/release.pub" ];then printf '%s' "$key" > "$data/release.pub";fi
if [ -f "$base/supervisor" ];then [ ! -L "$base/supervisor" ] && [ -x "$base/supervisor" ] || fail "Повреждён загрузчик";fi
if [ ! -f "$base/supervisor" ];then cp "$pkg/panel-linux-$arch" "$base/supervisor";chmod 700 "$base/supervisor";fi
if [ ! -e "$init" ];then
 tmp="$(mktemp "$ent/etc/init.d/.hs230.XXXXXX")"
 { echo '#!/bin/sh';echo '# homeserver-service-v1';echo "umask 077";printf 'exec "%s/supervisor" -service "%s" "%s" "$1"\n' "$base" "$base" "$data"; } > "$tmp"
 chmod 700 "$tmp"
 mv "$tmp" "$init"
fi
"$base/supervisor" -activate "$base" "$data" "$pkg"
echo "HomeServer — SaMBa UI установлена. Сведения о запуске: sh $init status"

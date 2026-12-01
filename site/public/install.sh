#!/bin/sh
set -eu

stage=
transfer=
phase=1
result=installing
rendered=0
bytes=0 total=0 rate=0
width=${COLUMNS:-}
[ -n "$width" ] || width=$(stty size 2>/dev/null </dev/tty | awk '{print $2}') || :
case "$width" in ''|*[!0-9]*) width=80 ;; esac
ansi=no
if [ -t 2 ] && [ "${TERM:-dumb}" != dumb ] && [ -z "${NO_COLOR:-}" ] && [ "$width" -ge 38 ]; then
    case "${LC_ALL:-${LC_CTYPE:-${LANG:-}}}" in *UTF-8*|*utf8*|*UTF8*) ansi=yes ;; esac
fi
warn='__OW_ACTIVE_DARK__' ok='__OW_SUCCESS_DARK__' muted='__OW_IDLE_DARK__' bad='__OW_FAILURE_DARK__' track='65;71;82'
light=no
if [ "$ansi" = yes ]; then
    background=${COLORFGBG:-}
    case "${background##*;}" in
      7|15) light=yes ;;
      '')
        if [ "$(uname -s)" = Darwin ] && [ "$(defaults read -g AppleInterfaceStyle 2>/dev/null || :)" != Dark ]; then
            light=yes
        fi ;;
    esac
fi
if [ "$light" = yes ]; then
    warn='__OW_ACTIVE_LIGHT__' ok='__OW_SUCCESS_LIGHT__' muted='__OW_IDLE_LIGHT__' bad='__OW_FAILURE_LIGHT__' track='184;187;198'
fi
bar_width=$((width - 4))
[ "$bar_width" -le 42 ] || bar_width=42

cleanup() {
    if [ -n "$transfer" ]; then kill "$transfer" 2>/dev/null || :; wait "$transfer" 2>/dev/null || :; fi
    if [ -n "$stage" ]; then rm -rf "$stage"; fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' HUP TERM

paint() {
    if [ "$ansi" = yes ]; then printf '\033[38;2;%sm%s\033[0m' "$1" "$2"; else printf '%s' "$2"; fi
}

render() {
    [ "$ansi" = yes ] || return 0
    if [ "$rendered" -ne 0 ]; then printf '\033[%sF\033[J' "$rendered"; fi
    case "$result:$phase" in
      installed:*) marker='__OW_SUCCESS_MARKER__ installed'; color="$ok"; phrase='Я дома!'; footer='Установка завершена.' ;;
      failed:*) marker='__OW_FAILURE_MARKER__ failed'; color="$bad"; phrase='Кажется, я застрял..'; footer='Установка остановлена, попробуйте еще раз.' ;;
      *:4) marker='__OW_ACTIVE_MARKER__ installing'; color="$warn"; phrase='Проверяю пакеты..'; footer='' ;;
      *:5) marker='__OW_ACTIVE_MARKER__ installing'; color="$warn"; phrase='Обустраиваюсь..'; footer='' ;;
      *) marker='__OW_ACTIVE_MARKER__ installing'; color="$warn"; phrase='Собираю вещи..'; footer='' ;;
    esac
    sprite='__OW_PUFF__'
    i=0
    while IFS= read -r row; do
        i=$((i + 1))
        printf '%b' "$row"
        case "$i" in
          2) printf '  \033[1mOpenwe\033[0m '; paint "$color" "$marker" ;;
          3) printf '  '; paint "$muted" "$phrase" ;;
        esac
        printf '\n'
    done <<SPRITE
$sprite
SPRITE
    printf '\n'
    i=0
    for label in 'Проверка системы' 'Подготовка установки' 'Загрузка Openwe' 'Проверка файлов' 'Установка'; do
        i=$((i + 1))
        if [ "$i" -lt "$phase" ] || [ "$result" = installed ]; then paint "$ok" '__OW_SUCCESS_MARKER__'
        elif [ "$i" -gt "$phase" ]; then paint "$muted" '__OW_IDLE_MARKER__'
        elif [ "$result" = failed ]; then paint "$bad" '__OW_FAILURE_MARKER__'
        else paint "$warn" '__OW_ACTIVE_MARKER__'; fi
        printf ' %s' "$label"
        if [ "$i" = 3 ] && [ "$phase" -ge 3 ]; then
            filled=0
            if [ "$total" -gt 0 ]; then
                percent=$((bytes * 100 / total)); [ "$percent" -le 100 ] || percent=100
                filled=$((percent * bar_width / 100))
                printf '%*s%3s%%' "$((bar_width - 20))" '' "$percent"
            fi
            printf '\n  '
            offset=0
            if [ "$phase" -gt 3 ]; then filled=$bar_width; bar_color="$ok"
            elif [ "$result" = failed ]; then bar_color="$bad"
            else bar_color="$warn"; fi
            if [ "$total" -eq 0 ] && [ "$phase" -eq 3 ]; then
                filled=$((bar_width / 4))
                offset=$((bytes / 32768 % (bar_width - filled + 1)))
            fi
            j=0
            while [ "$j" -lt "$bar_width" ]; do
                if [ "$j" -ge "$offset" ] && [ "$j" -lt "$((offset + filled))" ]; then
                    paint "$bar_color" '━'
                else paint "$track" '─'; fi
                j=$((j + 1))
            done
            printf '\n  '
            awk -v b="$bytes" -v t="$total" -v r="$rate" -v w="$bar_width" 'BEGIN {
                a=sprintf("%.1f MB",b/1000000); if(t>0)a=sprintf("%.1f / %.1f MB",b/1000000,t/1000000);
                s=sprintf("%.1f MB/s",r/1000000); printf "%s%*s",a,w-length(a),s
            }'
        elif [ "$i" = 3 ]; then printf '\n\n'; fi
        printf '\n'
    done
    printf '\n'
    if [ "$width" -lt 47 ] && [ "$result" = failed ]; then
        printf '%s\n%s\n' 'Установка остановлена,' 'попробуйте еще раз.'
    else printf '%s\n\n' "$footer"; fi
    rendered=17
}

step() {
    phase=$1
    if [ "$ansi" = yes ]; then render >&2
    else
        case "$phase" in
          1) printf '%s\n' '[1/5] Checking system' ;;
          3) printf '%s\n' '[2/5] Preparing installation' ;;
          3) printf '%s\n' '[3/5] Downloading Openwe' ;;
          4) printf '%s\n' '[4/5] Verifying files' ;;
          5) printf '%s\n' '[5/5] Installing' ;;
        esac >&2
    fi
}

fail() {
    code=$1; shift
    result=failed
    if [ "$ansi" = yes ]; then render >&2; else printf '%s\n' 'Openwe: installation stopped. Try again.' >&2; fi
    printf '%s\n' "$*" >&2
    if [ -n "$stage" ] && [ -s "$stage/diagnostics" ]; then cat "$stage/diagnostics" >&2; fi
    exit "$code"
}

download() {
    curl -fsSL --retry 2 --max-time 300 -D "$stage/headers" "$1" -o "$2" 2>>"$stage/diagnostics" &
    transfer=$!
    previous=0
    while [ "$ansi" = yes ] && kill -0 "$transfer" 2>/dev/null; do
        if [ -f "$2" ]; then bytes=$(wc -c <"$2" | tr -d '[:space:]'); fi
        total=$(awk '/^HTTP\// { n=0; ok=$2==200 } ok && tolower($1)=="content-length:" { n=$2+0 } END { printf "%.0f",n+0 }' "$stage/headers" 2>/dev/null) || total=0
        rate=$((bytes - previous)); [ "$rate" -ge 0 ] || rate=0
        previous=$bytes
        render >&2
        sleep 1
    done
    status=0
    wait "$transfer" || status=$?
    transfer=
    [ "$status" -eq 0 ] || return "$status"
    bytes=$(wc -c <"$2" | tr -d '[:space:]')
    total=$bytes
}

step 1
case "$(uname -s)/$(uname -m)" in
  Darwin/arm64) asset=openwe-macos.sh; app="$HOME/Library/Application Support/egg/bin/openwe" ;;
  Linux/x86_64) asset=openwe-linux.sh; app=/usr/local/bin/ow ;;
  *) fail 1 'Supported platforms: macOS Apple Silicon and Linux x64.' ;;
esac
step 2
umask 077
stage=$(mktemp -d) || fail 1 'Could not create an installation directory.'
repo=https://github.com/ipsdnstlshttps/openwe
latest=$(curl -fsSL --retry 2 --max-time 30 -o /dev/null -w '%{url_effective}' "$repo/releases/latest" 2>"$stage/diagnostics") || fail "$?" 'Could not find a stable Openwe release.'
tag=${latest#"$repo/releases/tag/"}
printf '%s\n' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || fail 1 'Invalid Openwe release version.'
base=$repo/releases/download/$tag
curl -fsSL --retry 2 --max-time 30 "$base/SHA256SUMS" -o "$stage/SHA256SUMS" 2>>"$stage/diagnostics" || fail "$?" 'Could not download Openwe checksums.'

step 3
download "$base/$asset" "$stage/$asset" || fail "$?" 'Could not download the Openwe package.'
step 4
expected=$(awk -v name="$asset" '$2 == name && length($1) == 64 && $1 ~ /^[0-9a-fA-F]+$/ {print tolower($1)}' "$stage/SHA256SUMS")
if command -v sha256sum >/dev/null 2>&1; then
    actual=$(sha256sum <"$stage/$asset") || fail "$?" 'Could not calculate SHA-256.'
else
    actual=$(shasum -a 256 <"$stage/$asset") || fail "$?" 'Could not calculate SHA-256.'
fi
[ "${actual%% *}" = "$expected" ] || fail 1 'Openwe package SHA-256 mismatch.'

step 5
has_tty=no
if ( : </dev/tty ) 2>/dev/null; then has_tty=yes; fi
status=0
if [ "$has_tty" = yes ]; then
    OPENWE_INSTALL_NO_START=1 sh "$stage/$asset" "$@" </dev/tty >"$stage/diagnostics" 2>&1 || status=$?
else
    OPENWE_INSTALL_NO_START=1 sh "$stage/$asset" "$@" </dev/null >"$stage/diagnostics" 2>&1 || status=$?
fi
# sudo on Linux may have written a prompt directly to the terminal.
if [ "$asset" = openwe-linux.sh ] && [ "$has_tty" = yes ]; then rendered=0; fi
[ "$status" -eq 0 ] || fail "$status" "System installation exited with code $status."
result=installed
if [ "$ansi" = yes ]; then render >&2; else printf '%s\n' 'Openwe installed.' >&2; fi
if [ "${OPENWE_INSTALL_NO_START:-0}" != 1 ] && [ "${1:-}" != --update ]; then
    "$app" --start-tray || :
    if [ "$has_tty" = yes ] && [ -t 1 ]; then
        cleanup
        trap - EXIT
        exec "$app" </dev/tty
    fi
fi

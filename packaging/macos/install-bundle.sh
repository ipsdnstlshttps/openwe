#!/bin/sh
set -eu

[ "$(uname -s)/$(uname -m)" = Darwin/arm64 ] && [ "$(id -u)" -ge 501 ] || {
  printf '%s\n' 'Запустите установщик от обычного пользователя macOS на Apple Silicon.' >&2
  exit 1
}
stage=$1
choice=keep
case "${2:-}" in
  --login-startup) choice=on ;;
  --no-login-startup) choice=off ;;
  --update|"") ;;
  *) exit 2 ;;
esac

app_data="$HOME/Library/Application Support/egg"
app_bin=$app_data/bin
target=$app_bin/openwe
command_dir=$HOME/.local/bin
command_path=$command_dir/openwe
short_path=$command_dir/ow

owns_link() {
  [ -L "$1" ] && [ "$(readlink "$1")" = "$target" ]
}

command_conflict() (
  name=$1
  candidate=$command_dir/$name
  if { [ -e "$candidate" ] || [ -L "$candidate" ]; } && ! owns_link "$candidate"; then
    printf '%s\n' "$candidate"
    exit 0
  fi
  search=$PATH:
  while [ -n "$search" ]; do
    dir=${search%%:*}
    search=${search#*:}
    candidate=${dir:-.}/$name
    if [ -x "$candidate" ] && [ ! -d "$candidate" ] && ! owns_link "$candidate"; then
      printf '%s\n' "$candidate"
      exit 0
    fi
  done
  exit 1
)

if conflict=$(command_conflict openwe); then
  printf 'Имя openwe уже занято (%s).\n' "$conflict" >&2
  exit 1
fi
short_conflict=$(command_conflict ow || true)
legacy_target=$app_bin/openwater
if [ "$short_conflict" = "$short_path" ] && [ -L "$short_path" ] &&
   [ "$(readlink "$short_path")" = "$legacy_target" ]; then
  short_conflict=
  legacy_short=yes
else
  legacy_short=no
fi
kind=fresh
for existing in "$target" "$legacy_target" "$app_bin/egg" "$app_data/settings.json" "$app_data/profiles.json" "$app_data/profile.json" "$app_data/warp-registration.json"; do
  if [ -e "$existing" ] || [ -L "$existing" ]; then
    kind=upgrade
    break
  fi
done

mkdir -p "$command_dir"
/usr/bin/install -d -m 700 "$app_bin"
transaction="$app_bin/.install-lock"
/bin/mkdir -m 700 "$transaction" || {
  printf '%s\n' 'Установка Openwe уже выполняется.' >&2
  exit 1
}
committed=no
replacing=no
new_link=no
new_short=no
end_install() {
  code=$?
  restored=yes
  trap - EXIT HUP INT TERM
  if [ "$committed" = no ]; then
    set +e
    if [ "$new_link" = yes ] && owns_link "$command_path"; then /bin/rm -f "$command_path"; fi
    if [ "$new_short" = yes ] && owns_link "$short_path"; then /bin/rm -f "$short_path"; fi
    if [ "$replacing" = yes ]; then
      for file in openwe xray; do
        if [ -f "$transaction/previous-$file" ]; then
          /bin/mv -f "$transaction/previous-$file" "$app_bin/$file" || restored=no
        else
          /bin/rm -f "$app_bin/$file" || restored=no
        fi
      done
    fi
  fi
  if [ "$restored" = yes ]; then
    /bin/rm -rf "$transaction"
  else
    printf '%s\n' 'Не удалось вернуть прежние бинарники. Резервная копия осталась в .install-lock.' >&2
  fi
  exit "$code"
}
trap end_install EXIT
trap 'exit 1' HUP INT TERM

for file in openwe xray; do
  if [ -L "$app_bin/$file" ] || { [ -e "$app_bin/$file" ] && [ ! -f "$app_bin/$file" ]; }; then
    printf '%s\n' 'В папке установки найден посторонний файл.' >&2
    exit 1
  fi
  if [ -f "$app_bin/$file" ]; then
    /bin/cp -p "$app_bin/$file" "$transaction/previous-$file"
  fi
  /usr/bin/install -m 755 "$stage/$file" "$transaction/$file"
done
if ! owns_link "$command_path"; then
  /bin/ln -sh "$target" "$command_path"
  new_link=yes
fi
if [ "$legacy_short" = no ] && [ -z "$short_conflict" ] && ! owns_link "$short_path"; then
  if /bin/ln -sh "$target" "$short_path"; then
    new_short=yes
  else
    short_conflict=$short_path
  fi
fi

replacing=yes
/bin/mv -f "$transaction/xray" "$app_bin/xray"
/bin/mv -f "$transaction/openwe" "$target"
printf '%s\n' 'macOS запросит права администратора для установки системного помощника.'
"$stage/openwe" --install-helper --core "$stage/xray"
committed=yes
if [ "$legacy_short" = yes ] && [ -L "$short_path" ] && [ "$(readlink "$short_path")" = "$legacy_target" ]; then
  /bin/ln -s "$target" "$transaction/ow"
  /bin/mv -f "$transaction/ow" "$short_path"
fi
old_command=$command_dir/openwater
if [ -L "$old_command" ] && [ "$(readlink "$old_command")" = "$legacy_target" ]; then
  /bin/rm -f "$old_command"
fi

if ! "$target" --configure-install "$kind" "$choice"; then
  printf '%s\n' 'Проверьте состояние фонового запуска в /puff.' >&2
fi
for legacy in egg eth; do
  old=$command_dir/$legacy
  if [ -L "$old" ] && [ "$(readlink "$old")" = "$app_bin/egg" ]; then
    /bin/rm -f "$old"
  fi
done
if [ -n "$short_conflict" ]; then
  printf 'Имя ow уже занято (%s). Доступна команда openwe.\n' "$short_conflict"
fi
/bin/rm -rf "$transaction"
trap - EXIT HUP INT TERM
if [ "${OPENWE_INSTALL_NO_START:-0}" != 1 ]; then
  "$target" --start-tray || true
fi
if [ "${2:-}" = --update ]; then
  exit 0
fi
if [ "${OPENWE_INSTALL_AUTO_START:-0}" = 1 ] && [ "${OPENWE_INSTALL_NO_START:-0}" != 1 ] && [ -t 1 ] && (: </dev/tty) 2>/dev/null; then
  exec "$target" </dev/tty
fi
printf '%s\n' 'Openwe установлен. Запустите ow или openwe.'
case ":$PATH:" in
  *":$command_dir:"*) ;;
  *) printf 'Если команда не найдена, запустите "%s".\n' "$command_path" ;;
esac

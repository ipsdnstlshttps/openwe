#!/bin/sh
# Invoked by install.sh and by the installed user's --uninstall command.
set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
umask 022

fail() { printf '%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" -eq 0 ] || fail 'Для системной установки Openwe нужны права администратора.'
uid=${SUDO_UID:-}
case "$uid" in ''|0|*[!0-9]*) fail 'Запустите Openwe от обычного пользователя.' ;; esac

dir=/usr/local/lib/openwe
bin=/usr/local/bin
unit=/etc/systemd/system/openwe@.service
login=/etc/systemd/user/openwe-login.service
service=openwe@$uid.service

exec 9>/run/openwe-install.lock
flock -n 9 || fail 'Установка или удаление Openwe уже выполняется.'

exists() { [ -e "$1" ] || [ -L "$1" ]; }
owned_file() {
    [ -f "$1" ] && [ ! -L "$1" ] && [ "$(stat -c '%u:%g:%a' "$1")" = "0:0:$2" ]
}
owned_alias() {
    [ -L "$1" ] && [ "$(readlink "$1")" = "$dir/openwe" ]
}

check_install_dir() {
    [ -d "$dir" ] && [ ! -L "$dir" ] && [ "$(stat -c '%u:%g:%a' "$dir")" = 0:0:755 ] ||
        fail 'Не удалось подтвердить принадлежность каталога Openwe.'
    for file in "$dir"/* "$dir"/.[!.]* "$dir"/..?*; do
        exists "$file" || continue
        case "${file##*/}" in
            openwe|xray|manage-installation) mode=755 ;;
            install-owner|openwe@.service|openwe-login.service) mode=644 ;;
            *) fail 'В системном каталоге Openwe есть посторонние файлы.' ;;
        esac
        owned_file "$file" "$mode" || fail 'Не удалось подтвердить принадлежность файла Openwe.'
    done
}

check_service() {
    owned_file "$unit" 644 &&
        { cmp -s "$unit" "$1" ||
          { [ "${2:-}" = legacy ] && sed '/^RuntimeDirectoryPreserve=restart$/d' "$1" | cmp -s "$unit" -; }; } ||
        fail 'Не удалось подтвердить принадлежность системной службы Openwe.'
    fragment=$(systemctl show "$service" --property=FragmentPath --value)
    overrides=$(systemctl show "$service" --property=DropInPaths --value)
    [ "$fragment" = "$unit" ] && [ -z "$overrides" ] ||
        fail 'Системная служба Openwe использует стороннюю конфигурацию.'
}

check_login_unit() {
    if exists "$login"; then
        owned_file "$login" 644 && cmp -s "$login" "$dir/openwe-login.service" ||
            fail 'Не удалось подтвердить принадлежность службы входа Openwe.'
    fi
}

own_instance_only() {
    loaded=$(systemctl list-units --all --type=service --no-legend --no-pager --plain 'openwe@*.service')
    installed=$(systemctl list-unit-files --type=service --no-legend --no-pager)
    instances=$(printf '%s\n%s\n' "$loaded" "$installed" |
        awk '$1 ~ /^openwe@.+\.service$/ {print $1}' | sort -u)
    [ -z "$instances" ] || [ "$instances" = "$service" ] ||
        fail 'В системе зарегистрирована служба Openwe другого пользователя.'
}

stopped_cleanly() {
    [ ! -e /sys/class/net/openwe0 ] ||
        fail 'Интерфейс Openwe ещё активен. Файлы установки сохранены.'
}

case "${1:-}:$#" in
    uninstall:1)
        check_install_dir
        owned_file "$dir/install-owner" 644 && [ "$(cat "$dir/install-owner")" = "$uid" ] ||
            fail 'Системная установка Openwe принадлежит другому пользователю.'
        own_instance_only
        check_service "$dir/openwe@.service"
        check_login_unit
        systemctl stop "$service"
        stopped_cleanly
        systemctl disable "$service" >&2
        [ ! -e "$login" ] || rm -- "$login"
        rm -- "$unit"
        systemctl daemon-reload
        for name in ow openwe; do
            if owned_alias "$bin/$name"; then rm -- "$bin/$name"; fi
        done
        rm -f -- "$dir/openwe" "$dir/xray" "$dir/manage-installation" "$dir/install-owner" \
            "$dir/openwe@.service" "$dir/openwe-login.service"
        rmdir -- "$dir"
        exit 0
        ;;
    install:6) ;;
    *) fail 'Неизвестная операция установки Openwe.' ;;
esac

cli=$2
xray=$3
system_unit=$4
login_unit=$5
manager=$6
owner=$(id -nu "$uid")

for name in ow openwe; do
    if exists "$bin/$name" && ! owned_alias "$bin/$name"; then
        fail "Уже существует команда $bin/$name."
    fi
done
own_instance_only
if exists "$dir"; then
    check_install_dir
    if exists "$dir/install-owner"; then
        [ "$(cat "$dir/install-owner")" = "$uid" ] ||
            fail 'Системная установка Openwe принадлежит другому пользователю.'
        check_service "$dir/openwe@.service"
    else
        [ "$instances" = "$service" ] ||
            fail 'Не удалось определить владельца прежней установки Openwe.'
        check_service "$system_unit" legacy
    fi
elif exists "$unit" || [ -n "$instances" ]; then
    fail 'Имя службы Openwe уже занято.'
fi

fresh=update
if exists "$login"; then check_login_unit; else fresh=fresh; fi
systemctl is-enabled --quiet "$service" && was_enabled=yes || was_enabled=no
was_active=no
claimed=no
changed=no
new_started=no
new_enabled=no
new_short=no
new_full=no

work=$(mktemp -d /usr/local/lib/.openwe.XXXXXX)
finish() {
    result=$?
    trap - EXIT HUP INT TERM
    if [ "$result" -ne 0 ]; then
        set +e
        restored=yes
        if [ "$new_started" = yes ]; then
            if ! systemctl stop "$service" || [ -e /sys/class/net/openwe0 ]; then
                printf 'Не удалось завершить новую службу. Резервная копия в %s.\n' "$work" >&2
                exit "$result"
            fi
        fi
        if [ "$new_enabled" = yes ]; then systemctl disable "$service" >&2 || restored=no; fi
        if [ "$changed" = yes ]; then
            if [ "$new_short" = yes ]; then rm -f -- "$bin/ow"; fi
            if [ "$new_full" = yes ]; then rm -f -- "$bin/openwe"; fi
            if [ -d "$work/previous" ]; then
                if [ -d "$dir" ]; then mv -- "$dir" "$work/failed" || restored=no; fi
                mv -- "$work/previous" "$dir" || restored=no
            elif [ ! -d "$work/current" ] && [ -d "$dir" ]; then
                mv -- "$dir" "$work/failed" || restored=no
            fi
            if [ -f "$work/unit" ]; then
                cp -p -- "$work/unit" "$unit" || restored=no
            else
                rm -f -- "$unit" || restored=no
            fi
            if [ -f "$work/login" ]; then
                cp -p -- "$work/login" "$login" || restored=no
            else
                rm -f -- "$login" || restored=no
            fi
            systemctl daemon-reload || restored=no
        fi
        if [ "$was_active" = yes ]; then
            if ! systemctl start "$service"; then
                printf '%s\n' 'Не удалось повторно запустить прежнюю службу Openwe.' >&2
                restored=no
            fi
        fi
        if [ "$claimed" = yes ]; then
            runuser -u "$owner" -- "$work/current/openwe" --linux-cancel-maintenance >&2 || restored=no
        fi
        if [ "$restored" = no ]; then
            printf 'Откат Openwe завершился с ошибкой. Резервная копия в %s.\n' "$work" >&2
            exit "$result"
        fi
    fi
    rm -rf -- "$work"
    exit "$result"
}
trap finish EXIT
trap 'exit 1' HUP INT TERM

# Staged files and their parent are root-owned. The original user runs checks
# so neither an old service socket nor its Xray receives any request from root.
chmod 755 "$work"
mkdir "$work/current"
install -m 0755 -- "$cli" "$work/current/openwe"
install -m 0755 -- "$xray" "$work/current/xray"
install -m 0755 -- "$manager" "$work/current/manage-installation"
install -m 0644 -- "$system_unit" "$work/current/openwe@.service"
install -m 0644 -- "$login_unit" "$work/current/openwe-login.service"
printf '%s\n' "$uid" > "$work/current/install-owner"
runuser -u "$owner" -- "$work/current/openwe" --version >&2
version=$(runuser -u "$owner" -- "$work/current/xray" version)
case "$version" in 'Xray 26.11.9 '*) ;; *) fail 'Для Linux TUN нужен Xray 26.11.9.' ;; esac

if exists "$unit"; then cp -p -- "$unit" "$work/unit"; fi
if exists "$login"; then cp -p -- "$login" "$work/login"; fi
if exists "$dir"; then
    state=$(systemctl show "$service" --property=ActiveState --value)
    case "$state" in
        active)
            runuser -u "$owner" -- "$work/current/openwe" --linux-check-idle >&2
            claimed=yes
            was_active=yes
            systemctl stop "$service"
            claimed=no
            ;;
        inactive|failed) ;;
        *) fail 'Дождитесь завершения фоновой операции Openwe и повторите установку.' ;;
    esac
fi
stopped_cleanly
changed=yes
if exists "$dir"; then mv -- "$dir" "$work/previous"; fi
mv -- "$work/current" "$dir"
install -d -m 0755 -- "$bin" /etc/systemd/user
install -m 0644 -- "$dir/openwe@.service" "$unit"
install -m 0644 -- "$dir/openwe-login.service" "$login"
systemctl daemon-reload
if [ "$was_enabled" = no ]; then
    new_enabled=yes
    systemctl enable "$service" >&2
fi
new_started=yes
systemctl start "$service"
ready=no
for attempt in 1 2 3; do
    if runuser -u "$owner" -- "$dir/openwe" --linux-check-service; then
        ready=yes
        break
    fi
    [ "$attempt" -eq 3 ] || sleep 1
done
[ "$ready" = yes ] || fail 'Новая служба Openwe не подтвердила готовность.'
if ! owned_alias "$bin/ow"; then
    ln -s -- "$dir/openwe" "$bin/ow"
    new_short=yes
fi
if ! owned_alias "$bin/openwe"; then
    ln -s -- "$dir/openwe" "$bin/openwe"
    new_full=yes
fi
printf '%s\n' "$fresh"

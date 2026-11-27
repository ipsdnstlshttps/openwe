#!/bin/sh
set -eu

if [ "$#" -ne 2 ] || [ "$(id -u)" -eq 0 ]; then
    printf '%s\n' "Запустите от обычного пользователя: sh $0 /путь/к/openwe /путь/к/xray" >&2
    exit 2
fi

cli=$1
xray=$2
case "$cli" in /*) ;; *) cli=$PWD/$cli ;; esac
case "$xray" in /*) ;; *) xray=$PWD/$xray ;; esac
source_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
manager=$source_dir/manage-installation.sh
if [ -e /etc/systemd/system/openwater@.service ] || [ -e /usr/local/lib/openwater/openwater ]; then
    printf '%s\n' 'Сначала удалите прежнюю установку командой openwater --uninstall. Профили и настройки сохранятся.' >&2
    exit 1
fi
test -c /dev/net/tun
command -v ip >/dev/null
"$cli" --linux-check-dns

mode=$(sudo /bin/sh -s -- install "$cli" "$xray" "$source_dir/openwe@.service" \
    "$source_dir/openwe-login.service" "$manager" < "$manager")
case "$mode" in
    fresh) /usr/local/bin/ow --linux-configure-install --fresh ;;
    update) /usr/local/bin/ow --linux-configure-install ;;
    *) printf '%s\n' 'Не удалось подтвердить установку Openwe.' >&2; exit 1 ;;
esac

if [ "${OPENWE_INSTALL_NO_START:-0}" != 1 ]; then
    /usr/local/bin/ow --start-tray || true
fi
if [ "${OPENWE_INSTALL_NO_START:-0}" != 1 ] && [ -t 0 ] && [ -t 1 ]; then
    exec /usr/local/bin/ow
fi
printf '%s\n' 'Openwe установлен. Запустите ow или openwe.'

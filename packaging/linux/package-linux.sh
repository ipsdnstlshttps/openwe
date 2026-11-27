#!/bin/sh
set -eu

if [ "$#" -ne 3 ]; then
    printf 'Использование: %s /путь/к/Openwe /путь/к/Xray /путь/к/install.sh\n' "$0" >&2
    exit 2
fi
dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
stage=$(mktemp -d)
output=$(mktemp "${3}.XXXXXX")
trap 'rm -rf "$stage"; rm -f "$output"' EXIT
install -m 755 "$1" "$stage/openwe"
install -m 755 "$2" "$stage/xray"
install -m 755 "$dir/install.sh" "$dir/manage-installation.sh" "$stage"
install -m 644 "$dir/openwe@.service" "$dir/openwe-login.service" "$stage"
COPYFILE_DISABLE=1 tar --format=ustar -czf "$stage/payload.tar.gz" -C "$stage" \
    openwe xray install.sh manage-installation.sh openwe@.service openwe-login.service
sum=$(shasum -a 256 < "$stage/payload.tar.gz")
{
    printf '#!/bin/sh\npayload_sha256=%s\n' "${sum%% *}"
    cat <<'HEADER'
set -eu
umask 077
if [ "$(uname -s)/$(uname -m)" != Linux/x86_64 ]; then
    printf '%s\n' 'Установщик предназначен для Linux x64.' >&2
    exit 1
fi
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
trap 'exit 1' HUP INT TERM
base64 -d > "$stage/payload.tar.gz" <<'OPENWE_PAYLOAD'
HEADER
    base64 < "$stage/payload.tar.gz" | fold -w 76
    cat <<'FOOTER'
OPENWE_PAYLOAD
actual=$(sha256sum < "$stage/payload.tar.gz")
if [ "${actual%% *}" != "$payload_sha256" ]; then
    printf '%s\n' 'Установщик повреждён.' >&2
    exit 1
fi
tar -xzf "$stage/payload.tar.gz" -C "$stage"
if [ -t 1 ] && ( : </dev/tty ) 2>/dev/null; then
    sh "$stage/install.sh" "$stage/openwe" "$stage/xray" </dev/tty
else
    sh "$stage/install.sh" "$stage/openwe" "$stage/xray"
fi
FOOTER
} > "$output"
chmod 755 "$output"
mv "$output" "$3"

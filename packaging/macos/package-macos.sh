#!/bin/sh
set -eu

if [ "$#" -ne 2 ]; then
  printf 'Использование: %s /путь/к/xray /путь/к/install.sh\n' "$0" >&2
  exit 2
fi

xray=$1
output=$2
project_dir=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
expected=53dedf34243b85cd637dd1041de5383373872e6e021105b7e8be876f5f0ea023
actual=$(/usr/bin/shasum -a 256 < "$xray")
[ "${actual%% *}" = "$expected" ] || { printf 'Контрольная сумма Xray не совпала.\n' >&2; exit 1; }
[ "$(uname -s)/$(uname -m)" = Darwin/arm64 ] || exit 1
make -C "$project_dir" build

stage=$(mktemp -d)
artifact=$(mktemp "${output}.XXXXXX")
trap 'rm -rf "$stage"; rm -f "$artifact"' EXIT
install -m 755 "$project_dir/bin/openwe" "$stage/openwe"
install -m 755 "$xray" "$stage/xray"
install -m 755 "$project_dir/packaging/macos/install-bundle.sh" "$stage/install-bundle.sh"
COPYFILE_DISABLE=1 tar -czf "$stage/payload.tar.gz" -C "$stage" openwe xray install-bundle.sh
payload_sum=$(/usr/bin/shasum -a 256 < "$stage/payload.tar.gz")
{
  printf '#!/bin/sh\npayload_sha256=%s\n' "${payload_sum%% *}"
  cat "$project_dir/packaging/macos/install-macos.in"
  /usr/bin/base64 -b 76 < "$stage/payload.tar.gz"
} > "$artifact"
chmod 755 "$artifact"
mv -f "$artifact" "$output"
printf 'Готово: %s\n' "$output"

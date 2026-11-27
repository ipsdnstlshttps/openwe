#!/bin/sh
set -eu
if [ "$#" -ne 5 ]; then
  printf '%s\n' 'Использование: package-release.sh <версия> <владелец/репозиторий> <xray> <закрытый RSA PEM вне проекта> <новая папка>' >&2
  exit 2
fi
version=$1
repository=$2
xray=$3
key=$4
output=$5
printf '%s\n' "$version" | /usr/bin/grep -Eq '^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$'
printf '%s\n' "$repository" | /usr/bin/grep -Eq '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'
[ "$(uname -s)/$(uname -m)" = Darwin/arm64 ] && [ ! -e "$output" ]
actual=$(/usr/bin/shasum -a 256 < "$xray")
[ "${actual%% *}" = 53dedf34243b85cd637dd1041de5383373872e6e021105b7e8be876f5f0ea023 ] || {
  printf '%s\n' 'Нужна проверенная сборка Xray 26.11.9.' >&2
  exit 1
}
project_dir=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
/usr/bin/openssl rsa -in "$key" -pubout -out "$work/publisher.pem" >/dev/null 2>&1
public_key=$(/usr/bin/base64 < "$work/publisher.pem" | /usr/bin/tr -d '\n')
mkdir "$work/components" "$work/release"
make -C "$project_dir" release-binary VERSION="$version" REPOSITORY="$repository" PUBLIC_KEY="$public_key" RELEASE_BINARY="$work/components/openwe"
/usr/bin/install -m 755 "$xray" "$work/components/xray"
/usr/bin/install -m 755 "$project_dir/packaging/macos/install-bundle.sh" "$work/components/install-bundle.sh"
archive=openwe-darwin-arm64.tar.gz
manifest=openwe-darwin-arm64.manifest
COPYFILE_DISABLE=1 /usr/bin/tar -czf "$work/release/$archive" -C "$work/components" openwe xray install-bundle.sh
{
  printf 'version %s\nplatform darwin-arm64\nxray-version 26.11.9\nsize %s\n' "$version" "$(/usr/bin/wc -c < "$work/release/$archive" | /usr/bin/tr -d ' ')"
  for file in "$archive" openwe xray install-bundle.sh; do
    directory=$work/components
    if [ "$file" = "$archive" ]; then directory=$work/release; fi
    hash=$(/usr/bin/shasum -a 256 < "$directory/$file")
    printf '%s %s\n' "$file" "${hash%% *}"
  done
} > "$work/release/$manifest"
/usr/bin/openssl dgst -sha256 -sign "$key" -out "$work/release/$manifest.sig" "$work/release/$manifest"
/usr/bin/openssl dgst -sha256 -verify "$work/publisher.pem" -signature "$work/release/$manifest.sig" "$work/release/$manifest"
{
  printf "#!/bin/sh\nrepository='%s'\npublic_key='%s'\n" "$repository" "$public_key"
  cat "$project_dir/packaging/macos/install-release.in"
} > "$work/release/install.sh"
chmod 755 "$work/release/install.sh"
mv "$work/release" "$output"
printf 'Релиз v%s собран в %s\n' "$version" "$output"

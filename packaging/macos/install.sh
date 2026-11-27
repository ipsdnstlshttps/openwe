#!/bin/sh
set -eu
project_dir=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
if [ "$#" -gt 1 ]; then
  printf 'Использование: %s [/путь/к/xray]\n' "$0" >&2
  exit 2
fi
core=${1:-"$HOME/Library/Application Support/egg/bin/xray"}
if [ ! -f "$core" ]; then
  printf 'Укажите путь к Xray 26.11.9 для macOS arm64.\n' >&2
  exit 1
fi
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
/bin/sh "$project_dir/packaging/macos/package-macos.sh" "$core" "$stage/install.sh"
/bin/sh "$stage/install.sh"

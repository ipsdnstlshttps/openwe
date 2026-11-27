#!/bin/sh
set -eu

install_openwe() {
    case "$(uname -s)/$(uname -m)" in
        Darwin/arm64) asset=openwe-macos.sh ;;
        Linux/x86_64) asset=openwe-linux.sh ;;
        *) printf '%s\n' 'Openwe поддерживает macOS Apple Silicon и Linux x64.' >&2; return 1 ;;
    esac

    repo=https://github.com/ipsdnstlshttps/openwe
    latest=$(curl -fsSL --retry 2 --max-time 30 -o /dev/null -w '%{url_effective}' "$repo/releases/latest") || {
        printf '%s\n' 'Не удалось найти последний стабильный выпуск Openwe.' >&2; return 1;
    }
    tag=${latest#"$repo/releases/tag/"}
    if ! printf '%s\n' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'; then
        printf '%s\n' 'Не удалось определить версию стабильного выпуска Openwe.' >&2; return 1
    fi

    umask 077
    stage=$(mktemp -d)
    trap 'rm -rf "$stage"' EXIT
    trap 'exit 1' HUP INT TERM
    base=$repo/releases/download/$tag
    if ! curl -fsSL --retry 2 --max-time 30 "$base/SHA256SUMS" -o "$stage/SHA256SUMS" ||
       ! curl -fsSL --retry 2 --max-time 300 "$base/$asset" -o "$stage/$asset"; then
        printf '%s\n' 'Не удалось скачать комплект Openwe или его контрольные суммы.' >&2; return 1
    fi

    expected=$(awk -v name="$asset" '$2 == name && length($1) == 64 && $1 ~ /^[0-9a-fA-F]+$/ {print tolower($1)}' "$stage/SHA256SUMS")
    if command -v sha256sum >/dev/null 2>&1; then
        actual=$(sha256sum < "$stage/$asset")
    else
        actual=$(shasum -a 256 < "$stage/$asset")
    fi
    if [ "${actual%% *}" != "$expected" ]; then
        printf '%s\n' 'Контрольная сумма комплекта Openwe не совпала.' >&2; return 1
    fi
    if ( : </dev/tty ) 2>/dev/null; then
        sh "$stage/$asset" "$@" </dev/tty
    else
        sh "$stage/$asset" "$@" </dev/null
    fi
}

install_openwe "$@"

#!/bin/sh
# Run as the desktop user. Only the installer and the OS-provided tools are needed.
set -eu
base=https://github.com/luooofan/t3code/releases/download/frontend-updater
case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) echo "Use the Windows PowerShell installer on Windows." >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo "This installer requires an x64 or ARM64 system." >&2; exit 1 ;;
esac
if [ "$os" = darwin ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
  arch=arm64
fi
name="t3-frontend-$os-$arch"
mkdir -p "$HOME/.t3"
tmp=$(mktemp -d "$HOME/.t3/installer.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
curl -fsSL --retry 3 "$base/SHA256SUMS" -o "$tmp/sums"
expected=$(awk -v file="$name" '$2 == file { print $1 }' "$tmp/sums")
curl -fsSL --retry 3 "$base/$name?sha256=$expected" -o "$tmp/$name"
if command -v sha256sum >/dev/null; then
  hash=$(sha256sum < "$tmp/$name")
else
  hash=$(shasum -a 256 < "$tmp/$name")
fi
if [ -z "$expected" ] || [ "${hash%% *}" != "$expected" ]; then
  echo "Updater SHA-256 mismatch. Nothing installed." >&2
  exit 1
fi
chmod 700 "$tmp/$name"
"$tmp/$name" install "$@"

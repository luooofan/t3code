#!/usr/bin/env bash
# Download the custom T3 Code web frontend that matches the installed desktop app.
#
#   curl -fsSL -o update-frontend.sh \
#     https://github.com/luooofan/t3code/releases/download/v0.1.16-custom/update-frontend.sh
#   chmod +x update-frontend.sh
#   ./update-frontend.sh
#
# The default folder is ~/.t3/custom-frontend. In T3 Code, choose
# View → Use Custom Frontend… and select that folder once. Later runs replace
# the files there, and the desktop app reloads when index.html changes.
#
#   ./update-frontend.sh --version 0.1.16
#   ./update-frontend.sh --app "/Applications/T3 Code (Beta).app"
#   T3CODE_FRONTEND_DIR=~/t3-frontend ./update-frontend.sh

set -euo pipefail

REPO="${T3CODE_FRONTEND_REPO:-luooofan/t3code}"
DEST="${T3CODE_FRONTEND_DIR:-${HOME}/.t3/custom-frontend}"
VERSION="${T3CODE_VERSION:-}"
APP="${T3CODE_APP:-}"
DRY_RUN=0

usage() {
  cat <<'EOF'
Usage: update-frontend.sh [--dir PATH] [--version VERSION] [--app APP] [--repo OWNER/NAME] [--dry-run]

Downloads the custom web frontend for the installed T3 Code version and
replaces the frontend folder. The default folder is ~/.t3/custom-frontend.
EOF
}

release_tag_for() {
  local version="$1"
  version="${version#v}"
  printf 'v%s-custom' "$version"
}

valid_tag() {
  case "$1" in
    v[0-9]*) ;;
    *) return 1 ;;
  esac
  case "$1" in
    *[!A-Za-z0-9._-]*) return 1 ;;
  esac
}

trim() {
  local value="$1"
  value="${value#"${value%%[![:space:]]*}"}"
  value="${value%"${value##*[![:space:]]}"}"
  printf '%s' "$value"
}

macos_version() {
  local app="$1"
  local plist="${app}/Contents/Info.plist"
  local version=""
  [[ -f "$plist" ]] || return 1
  if [[ -x /usr/libexec/PlistBuddy ]]; then
    version="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$plist" 2>/dev/null || true)"
  fi
  if [[ -z "$version" ]] && command -v defaults >/dev/null 2>&1; then
    version="$(defaults read "${plist%.plist}" CFBundleShortVersionString 2>/dev/null || true)"
  fi
  version="$(trim "$version")"
  [[ -n "$version" ]] || return 1
  printf '%s' "$version"
}

add_candidate() {
  local app="$1"
  local existing
  [[ -n "$app" && -d "$app" ]] || return 0
  case "$app" in
    */.Trash/* | */Trash/*) return 0 ;;
  esac
  for existing in ${CANDIDATES+"${CANDIDATES[@]}"}; do
    [[ "$existing" == "$app" ]] && return 0
  done
  CANDIDATES[${#CANDIDATES[@]}]="$app"
}

discover_macos_apps() {
  CANDIDATES=()
  local found
  if [[ -n "$APP" ]]; then
    add_candidate "$APP"
    return 0
  fi
  for found in \
    "/Applications/T3 Code.app" \
    "/Applications/T3 Code (Beta).app" \
    "/Applications/T3 Code (Nightly).app" \
    "${HOME}/Applications/T3 Code.app" \
    "${HOME}/Applications/T3 Code (Beta).app" \
    "${HOME}/Applications/T3 Code (Nightly).app"; do
    add_candidate "$found"
  done
  if command -v mdfind >/dev/null 2>&1; then
    while IFS= read -r found; do
      add_candidate "$found"
    done < <(mdfind 'kMDItemCFBundleIdentifier == "com.t3tools.t3code"' 2>/dev/null || true)
  fi
}

resolve_version() {
  local app version found_version="" found_app="" conflicts=0
  if [[ -n "$VERSION" ]]; then
    VERSION="$(trim "$VERSION")"
    return 0
  fi
  if [[ "$(uname -s)" != "Darwin" ]]; then
    echo "Pass --version or set T3CODE_VERSION. Automatic detection is for macOS." >&2
    exit 1
  fi
  discover_macos_apps
  for app in ${CANDIDATES+"${CANDIDATES[@]}"}; do
    version="$(macos_version "$app" || true)"
    [[ -n "$version" ]] || continue
    if [[ -z "$found_version" ]]; then
      found_version="$version"
      found_app="$app"
    elif [[ "$version" != "$found_version" ]]; then
      conflicts=1
      echo "Found ${found_app} (${found_version})" >&2
      echo "Found ${app} (${version})" >&2
    fi
  done
  if [[ "$conflicts" -eq 1 ]]; then
    echo "Pass --version or --app to choose one install." >&2
    exit 1
  fi
  if [[ -z "$found_version" ]]; then
    echo "Could not find an installed T3 Code app. Pass --version or --app." >&2
    exit 1
  fi
  VERSION="$found_version"
  echo "Using ${found_app} (${VERSION})" >&2
}

install_zip() {
  local zip="$1"
  local dest="$2"
  local staging
  staging="$(mktemp -d "${TMPDIR:-/tmp}/t3-frontend.XXXXXX")"
  unzip -q "$zip" -d "$staging"
  if [[ ! -f "${staging}/index.html" ]]; then
    echo "The release archive has no index.html at its root." >&2
    rm -rf "$staging"
    exit 1
  fi
  if ! command -v rsync >/dev/null 2>&1; then
    echo "rsync is required to update the frontend folder." >&2
    rm -rf "$staging"
    exit 1
  fi
  mkdir -p "$dest"
  # Assets land first. index.html is excluded from --delete, so the previous
  # page keeps its files until the new index.html is copied last. The desktop
  # app reloads when that file's mtime or size changes.
  rsync -a --checksum --delete --exclude=index.html "${staging}/" "${dest}/"
  cp "${staging}/index.html" "${dest}/index.html"
  rm -rf "$staging"
}

main() {
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --dir)
        DEST="$2"
        shift 2
        ;;
      --version)
        VERSION="$2"
        shift 2
        ;;
      --app)
        APP="$2"
        shift 2
        ;;
      --repo)
        REPO="$2"
        shift 2
        ;;
      --dry-run)
        DRY_RUN=1
        shift
        ;;
      -h | --help)
        usage
        exit 0
        ;;
      *)
        echo "Unknown argument: $1" >&2
        usage >&2
        exit 1
        ;;
    esac
  done

  # A managed site must never fall through to rsync, even if the
  # updater is absent, busy, or recovering from an interrupted change.
  local manager="$HOME/.t3/frontend-updater"
  if [[ -e "$manager/deployment.json" || -e "$manager/deployment.pending" || -e "$manager/site.pending" || -e "$manager/install.pending" ]]; then
    if [[ "$REPO" != luooofan/t3code || "$DEST" != "$HOME/.t3/custom-frontend" ]]; then
      echo "Managed Mac: use the configured repository and shared frontend directory." >&2
      exit 1
    fi
    if [[ -n "$APP" && -z "$VERSION" ]]; then resolve_version; fi
    local args=(update)
    if [[ -n "$VERSION" ]]; then args+=(--version "$VERSION"); fi
    if [[ "$DRY_RUN" -eq 1 ]]; then
      printf 'Managed update (dry run): %q ' "$manager/t3-frontend"
      printf '%q ' "${args[@]}"
      printf '\n'
      return 0
    fi
    [[ "$("$manager/t3-frontend" deployment-protocol)" == 1 ]] || {
      echo "Install the managed updater before retrying." >&2
      exit 1
    }
    exec "$manager/t3-frontend" "${args[@]}"
  fi

  resolve_version
  local tag url zip
  tag="$(release_tag_for "$VERSION")"
  if ! valid_tag "$tag"; then
    echo "Unsupported version: ${VERSION}" >&2
    exit 1
  fi
  url="https://github.com/${REPO}/releases/download/${tag}/t3code-web.zip"
  echo "Release ${tag}"
  echo "Folder ${DEST}"
  if [[ "$DRY_RUN" -eq 1 ]]; then
    echo "$url"
    exit 0
  fi

  zip="$(mktemp "${TMPDIR:-/tmp}/t3code-web.XXXXXX.zip")"
  if ! curl -fL --retry 3 --retry-delay 2 -o "$zip" "$url"; then
    echo "No frontend release at ${url}" >&2
    echo "custom/actions has to be published for this desktop version first." >&2
    rm -f "$zip"
    exit 2
  fi
  install_zip "$zip" "$DEST"
  rm -f "$zip"
  echo "Updated ${DEST}"
  echo "In T3 Code, choose View → Use Custom Frontend… and select that folder."
  echo "The window reloads on its own the next time this script replaces the files."
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi

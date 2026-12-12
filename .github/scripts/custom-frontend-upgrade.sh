#!/usr/bin/env bash
# Stage the next stable source snapshot in a clean checkout of custom/actions.
set -euo pipefail

target=${1:?expected an upstream stable tag}
expected=${2:?expected the release commit SHA}
marker=.github/custom-frontend-base
read -r base previous < "$marker"
for tag in "$base" "$target"; do
  [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1
done
[[ $previous =~ ^[0-9a-f]{40}$ && $expected =~ ^[0-9a-f]{40}$ ]] || exit 1
if [[ "$base" == "$target" ]]; then
  test "$previous" = "$expected"
  exit 0
fi
if [[ -n "$(git status --porcelain)" ]] || ! printf '%s\n' "$base" "$target" | sort -V -C; then
  echo "Use a clean checkout and a newer stable version." >&2
  exit 1
fi

git fetch --no-tags --depth=1 https://github.com/pingdotgg/t3code.git \
  "refs/tags/$base:refs/tags/$base" "refs/tags/$target:refs/tags/$target"
test "$(git rev-parse "refs/tags/$base^{commit}")" = "$previous"
test "$(git rev-parse "refs/tags/$target^{commit}")" = "$expected"

# Keep the fork's workflows. GITHUB_TOKEN cannot update workflow files.
# Carry the actual local delta, including later manual conflict resolutions.
patch="$(mktemp)"
trap 'rm -f "$patch"' EXIT
paths=(. ':(exclude).github/workflows' ":(exclude)$marker")
git diff --binary "$previous" HEAD -- "${paths[@]}" > "$patch"
git restore --source="$expected" --staged --worktree -- "${paths[@]}"
printf '%s %s\n' "$target" "$expected" > "$marker"
git add "$marker"
if ! git apply --3way --index "$patch"; then
  echo "::error::Cannot migrate $base to $target. Resolve the custom frontend changes manually."
  git diff --name-only --diff-filter=U
  exit 1
fi

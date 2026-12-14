#!/usr/bin/env bash
# currency reports every pin that trails its latest release: the mise tools, and the FROM tag of
# each compose/*/Dockerfile, against the image's highest release tag with the same prefix, such as
# v, and the same suffix, such as -alpine. It prints one line for each,
# `<where>: <item> <pin> -> <latest>`, and exits 1 when there is any. A scan that fails exits
# nonzero with nothing on stdout and its diagnostics on stderr. It reads the network and writes
# nothing. Run it through `mise run currency`.
# See architecture/principles/rolling-currency.md
set -euo pipefail
cd "$(dirname "$0")/.."

trailing_mise_tools() {
  local pins tool pin latest
  pins=$(mise ls --current --no-global --json |
    jq -r 'to_entries[] | .key as $tool | .value[] | "\($tool) \(.requested_version)"') || return
  while read -r -u 3 tool pin; do
    latest=$(mise latest "$tool") || return
    if [ -z "$latest" ]; then
      echo "FAIL: mise latest $tool found no version; check the network or GitHub's rate limit, then rerun" >&2
      return 1
    fi
    if [ "$pin" != "$latest" ]; then
      echo "mise.toml: $tool $pin -> $latest"
    fi
  done 3<<<"$pins"
}

latest_image_tag() {
  local image=$1 pin=$2 prefix version suffix tags latest
  prefix=${pin%%[0-9]*}
  version=${pin#"$prefix"}
  suffix=${version#"${version%%[!0-9.]*}"}
  tags=$(crane ls "$image") || return
  latest=$(awk -v prefix="$prefix" -v suffix="$suffix" '
    index($0, prefix) == 1 && substr($0, length($0) - length(suffix) + 1) == suffix {
      release = substr($0, length(prefix) + 1, length($0) - length(prefix) - length(suffix))
      if (release ~ /^[0-9]+(\.[0-9]+)+$/) print release
    }' <<<"$tags" | sort -V | tail -n1) || return
  if [ -z "$latest" ]; then
    echo "FAIL: crane ls $image found no release tag like $pin" >&2
    return 1
  fi
  echo "$prefix$latest$suffix"
}

trailing_images() {
  local dockerfile ref image pin latest
  for dockerfile in compose/*/Dockerfile; do
    ref=$(awk '$1 == "FROM" { print $2; exit }' "$dockerfile") || return
    image=${ref%:*}
    pin=${ref##*:}
    latest=$(latest_image_tag "$image" "$pin") || return
    if [ "$pin" != "$latest" ]; then
      echo "$dockerfile: $image $pin -> $latest"
    fi
  done
}

lines=$(trailing_mise_tools)
trailing=${lines:+$lines$'\n'}
lines=$(trailing_images)
trailing+=${lines:+$lines$'\n'}
if [ -n "$trailing" ]; then
  printf '%s' "$trailing"
  exit 1
fi

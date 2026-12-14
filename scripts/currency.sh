#!/usr/bin/env bash
# currency reports every mise.toml pin that trails its latest release. It prints one line for each,
# `<where>: <item> <pin> -> <latest>`, and exits 1 when there is any. A scan that fails exits
# nonzero with nothing on stdout and its diagnostics on stderr. It reads the network and writes
# nothing. Run it through `mise run currency`.
# See architecture/principles/rolling-currency.md
set -euo pipefail
cd "$(dirname "$0")/.."

pins=$(mise ls --current --no-global --json |
  jq -r 'to_entries[] | .key as $tool | .value[] | "\($tool) \(.requested_version)"')
trailing=
while read -r -u 3 tool pin; do
  latest=$(mise latest "$tool")
  if [ -z "$latest" ]; then
    echo "FAIL: mise latest $tool found no version; check the network or GitHub's rate limit, then rerun" >&2
    exit 1
  fi
  if [ "$pin" != "$latest" ]; then
    trailing+="mise.toml: $tool $pin -> $latest"$'\n'
  fi
done 3<<<"$pins"
if [ -n "$trailing" ]; then
  printf '%s' "$trailing"
  exit 1
fi

#!/usr/bin/env bash
# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# hack/docs-reference.sh: writes the help of the commands that people call to docs/reference/<command>.txt,
# and the targets of make as a table to docs/reference/make.txt. docs/reference/commands.md shows them.
set -euo pipefail
cd "$(dirname "$0")/.."

bin=$(mktemp -d)
trap 'rm -r "$bin"' EXIT
# Not with go run: it also prints what it downloads. A command without arguments prints its usage.
for name in ectoctl-demo e2e-console; do
  go build -o "$bin/$name" "./cmd/$name"
  { "$bin/$name" --help 2>&1 || true; } | sed "s/^[a-z0-9 -]*: usage:/usage:/" | expand -t 4 > "docs/reference/$name.txt"
done
{
  echo "| Target | Does |"
  echo "|---|---|"
  make --no-print-directory -s help | sed "s/</\&lt;/g; s/^\([^\t]*\)\t\(.*\)\$/| \`make \1\` | \2 |/"
} > docs/reference/make.txt

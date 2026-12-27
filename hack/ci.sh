#!/usr/bin/env bash
# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# What CI runs, in groups. A group is one job of .github/workflows/ci.yml, and the same command
# runs it here:
#
#   hack/ci.sh list             the groups
#   hack/ci.sh run GROUP        runs one
#   hack/ci.sh matrix WHAT...   the jobs of draft, ready or weekly, or of groups, as JSON for the workflow
#   hack/ci.sh DIR [GROUP]      runs e2e, or another group, with the core of the directory DIR. The CI of
#                               core calls this. The logs go to artifacts/
#
# It enters the dev shell by itself. Logs go to CI_LOGS, or to a new temporary directory that a
# failed run names. The tests keep their data in memory, in TMPDIR_ROOT (/dev/shm).
#
# The groups are in hack/ci-groups.sh, with a function run_<group> for each that is not here, and
# prepare, which runs before the dev shell. CI_GROUPS names another file, for a test. The repositories
# of the providers have the same script, without the call with DIR.
set -euo pipefail
here=$PWD
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

say() { echo ">> $*" >&2; }
warn() { if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::warning title=$1::$2"; else say "$1: $2"; fi; }

run_lint() {
  local scripts
  make vet lint
  mapfile -t scripts < <(git ls-files --cached --others --exclude-standard '*.sh')
  tool shellcheck shellcheck "${scripts[@]}"
  # actionlint runs shellcheck on the scripts in the workflows.
  tool "actionlint shellcheck" actionlint
  tool zizmor zizmor --offline --no-progress .github
  tool renovate renovate-config-validator --strict --no-global .github/renovate.json5
  .github/scripts/test.sh
}

run_generated() {
  local before; before=$(git status --porcelain; git diff | sha256sum)
  make generated
  [ "$before" = "$(git status --porcelain; git diff | sha256sum)" ] && return
  say "these files were not current: run make generated and commit them"
  git status --porcelain
  git --no-pager diff --stat
  return 1
}

run_govulncheck() { tool govulncheck govulncheck -test -tags e2e ./...; }

# tool PACKAGES COMMAND... runs a command with packages of the flake's nixpkgs.
tool() {
  local packages=() p; for p in $1; do packages+=("nixpkgs#$p"); done; shift
  nix shell --inputs-from "$root" "${packages[@]}" --command "$@"
}

# suite FLAGS... -- PACKAGES... runs go test. A package that fails runs once more, and one that passes
# then is reported as flaky: a warning here, an issue on main.
suites=0
suite() {
  local flags=() packages log again
  while [ "$1" != -- ]; do flags+=("$1"); shift; done; shift
  packages=("$@")
  suites=$((suites + 1)); log=$logs/$group-$suites.log
  gotest "$log" && return
  mapfile -t again < <(grep -aE '^FAIL[[:space:]]+[^[:space:]]+' "$log" | grep -avE '\[(build|setup) failed\]' | awk '{print $2}' | sort -u)
  if [ ${#again[@]} = 0 ] || grep -aqE '^FAIL.*\[(build|setup) failed\]' "$log"; then return 1; fi
  say "failed, once more: ${again[*]}"
  packages=("${again[@]}")
  gotest "${log%.log}-again.log" || return 1
  { echo "### $group passed only when run again"; echo; grep -aE '^[[:space:]]*--- FAIL|^[[:space:]]*\[(FAILED|TIMEDOUT|PANICKED)\] in|^panic|^FAIL' "$log" | sort -u | head -40 | sed 's/^/    /'; echo; } >> "$logs/flaky.md"
  warn "Flaky" "$group: ${again[*]} passed only when run again"
}
gotest() {
  local rc
  say "go test ${flags[*]} ${packages[*]}"
  set +e # the result is that of go test, not of the filters
  go test -count=1 -v "${flags[@]}" "${packages[@]}" 2>&1 | sed -u 's/\x1b\[[0-9;]*m//g' | tee "$1" |
    grep --line-buffered -aE '^(ok|FAIL|panic|Ran )|^[[:space:]]*--- (FAIL|SKIP)|\[(FAILED|TIMEDOUT|PANICKED)\]|DATA RACE|\.go:[0-9]+:[0-9]+:'
  rc=${PIPESTATUS[0]}
  set -e
  return "$rc"
}

groups=
# shellcheck disable=SC2329 # hack/ci-groups.sh may replace it
prepare() { :; }
# shellcheck source=hack/ci-groups.sh
. "${CI_GROUPS:-hack/ci-groups.sh}"

# matrix prints {"include": [{name, minutes}]}.
matrix() {
  local what
  for what in "$@"; do
    case $what in
      draft) awk '$2 == "draft" { print $1, $3 }' <<<"$groups" ;;
      ready) awk '$2 == "draft" || $2 == "ready" { print $1, $3 }' <<<"$groups" ;;
      weekly) awk 'NF && $2 != "manual" { print $1, $3 }' <<<"$groups" ;;
      *) awk -v g="$what" '$1 == g { print $1, $3; found = 1 } END { exit !found }' <<<"$groups" || { say "$what is no group: hack/ci.sh list"; return 2; } ;;
    esac
  done | jq -Rnc '{include: [inputs | split(" ") | {name: .[0], minutes: (.[1] | tonumber)}]}'
}

run() {
  group=$1
  awk -v g="$group" '$1 == g { found = 1 } END { exit !found }' <<<"$groups" || { say "$group is no group: hack/ci.sh list"; exit 2; }
  if [ "${ECTOBASE_CI_SHELL:-}" != "$root" ]; then
    prepare "$group"
    # The core of with_core brings ectoctl too.
    local flags; read -ra flags <<<"${E2E_NIX_FLAGS:-}"
    ECTOBASE_CI_SHELL=$root exec nix shell --inputs-from "$root" nixpkgs#jq --command \
      nix develop "${flags[@]}" --command "$0" run "$group"
  fi
  export GOWORK=off
  tmp=$(mktemp -d -p "${TMPDIR_ROOT:-/dev/shm}" ci.XXXX)
  trap 'chmod -R u+w "$tmp" 2>/dev/null; rm -rf "$tmp"' EXIT
  logs=${CI_LOGS:-$(mktemp -d -t ectobase-ci.XXXX)}; mkdir -p "$logs"; logs=$(cd "$logs" && pwd)
  local rc=0
  # The function runs outside of a condition, so that set -e holds in it.
  set +e
  (set -e; export TMPDIR=$tmp; "run_${group//-/_}")
  rc=$?
  set -e
  if [ $rc = 0 ]; then say "$group passed"; else say "$group FAILED, logs in $logs"; fi
  exit $rc
}

# with_core DIR [GROUP]: git leaves files out that it does not know, and a checkout of CI is shallow.
with_core() {
  local dir; dir=$(cd "$here" && cd "$1" 2>/dev/null && pwd) || { say "there is no directory $1"; exit 2; }
  [ -e "$dir/flake.nix" ] || { say "$dir is no checkout of core"; exit 2; }
  export E2E_NIX_FLAGS="${E2E_NIX_FLAGS:-} --override-input ectobase git+file://$dir?shallow=1"
  export CI_LOGS=${CI_LOGS:-$root/artifacts}
  run "${2:-e2e}"
}

case ${1:-} in
  list) awk 'NF { name = $1; sub(/^[^ ]+ +[^ ]+ +[0-9]+ +/, ""); printf "%-15s %s\n", name, $0 }' <<<"$groups" ;;
  matrix) shift; matrix "$@" ;;
  run) shift; [ $# -gt 0 ] || { say "which group? hack/ci.sh list"; exit 2; }; run "$@" ;;
  */*) with_core "$@" ;;
  *) sed -n '5,/^set /{/^set /d;s/^# \{0,1\}//;p}' "$0" >&2; exit 2 ;;
esac

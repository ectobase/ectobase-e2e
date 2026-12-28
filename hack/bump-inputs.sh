#!/usr/bin/env bash
# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# hack/bump-inputs.sh: moves the pins of core and the providers in flake.lock to their main branches, and
# core's ERI module in go.mod to the same commit of core. Prints what moved as a table in Markdown, for the
# workflow bump-inputs, and nothing if all of it was current.
set -euo pipefail
cd "$(dirname "$0")/.."

inputs=(ectobase provider-ceph provider-ch provider-evpn provider-local-ephemeral provider-ovn)
export GOWORK=off GOFLAGS=

# rev INPUT prints the commit that flake.lock has.
rev() { jq -r --arg i "$1" '.nodes[.nodes.root.inputs[$i]].locked.rev' flake.lock; }
repo() { jq -r --arg i "$1" '.nodes[.nodes.root.inputs[$i]].locked.repo' flake.lock; }

declare -A old
for i in "${inputs[@]}"; do old[$i]=$(rev "$i"); done
nix flake update "${inputs[@]}" >&2
go get "github.com/ectobase/ectobase/eri@$(rev ectobase)" >&2
go mod tidy >&2

table=
for i in "${inputs[@]}"; do
  new=$(rev "$i") name=$(repo "$i")
  [ "$new" != "${old[$i]}" ] || continue
  url=https://github.com/ectobase/$name
  table+="| $name | [${old[$i]:0:12}]($url/commit/${old[$i]}) | [${new:0:12}]($url/commit/$new) | [what changed]($url/compare/${old[$i]}...$new) |"$'\n'
done
[ -z "$table" ] || printf '| Repository | From | To | |\n| --- | --- | --- | --- |\n%s' "$table"

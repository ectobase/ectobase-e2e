// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for line, want := range map[string]call{
		"console web":                        {verb: "console", name: "web"},
		"console web -- uname -r":            {verb: "console", name: "web", command: "uname -r"},
		"console web --epoch 2 -- sync":      {verb: "console", name: "web", command: "sync", epoch: 2},
		"console --epoch=2 web":              {verb: "console", name: "web", epoch: 2},
		"break central":                      {verb: "break", kind: "central"},
		"repair cell cell-b":                 {verb: "repair", kind: "cell", name: "cell-b"},
		"break host ectobase-e2e-worker2":    {verb: "break", kind: "host", name: "ectobase-e2e-worker2"},
		"console web -- dd if=/dev/vda --to": {verb: "console", name: "web", command: "dd if=/dev/vda --to"},
	} {
		if got, err := parse(strings.Fields(line)); err != nil || got != want {
			t.Errorf("ectoctl demo %s: %+v, %v; want %+v", line, got, err, want)
		}
	}
	for _, line := range []string{"", "help", "console", "console a b", "console web --", "console web --live", "console web --epoch", "console web --epoch x",
		"move web --to cell-b", "break", "break host", "break host nix",
		"break central now", "repair cell", "break cell cell-c"} {
		if got, err := parse(strings.Fields(line)); err == nil {
			t.Errorf("ectoctl demo %s passes as %+v", line, got)
		}
	}
}

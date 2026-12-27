// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

func TestParse(t *testing.T) {
	for line, want := range map[string]call{
		"console web":                        {verb: "console", name: "web"},
		"console web -- uname -r":            {verb: "console", name: "web", command: "uname -r"},
		"console web --epoch 2 -- sync":      {verb: "console", name: "web", command: "sync", epoch: 2},
		"console --epoch=2 web":              {verb: "console", name: "web", epoch: 2},
		"move web --to cell-b":               {verb: "move", name: "web", to: harness.CellB},
		"move --live web --to=cell-a":        {verb: "move", name: "web", to: harness.CellA, live: true},
		"break central":                      {verb: "break", kind: "central"},
		"repair cell cell-b":                 {verb: "repair", kind: "cell", name: "cell-b"},
		"break host ectobase-e2e-worker2":    {verb: "break", kind: "host", name: "ectobase-e2e-worker2"},
		"console web -- dd if=/dev/vda --to": {verb: "console", name: "web", command: "dd if=/dev/vda --to"},
	} {
		if got, err := parse(strings.Fields(line)); err != nil || got != want {
			t.Errorf("demo %s: %+v, %v; want %+v", line, got, err, want)
		}
	}
	for _, line := range []string{"", "help", "console", "console a b", "console web --", "console web --live", "console web --epoch", "console web --epoch x",
		"move web", "move web --to cell-c", "move web --to", "move web --to cell-b -- ls", "break", "break host", "break host nix",
		"break central now", "repair cell", "break cell cell-c"} {
		if got, err := parse(strings.Fields(line)); err == nil {
			t.Errorf("demo %s passes as %+v", line, got)
		}
	}
}

func TestMoved(t *testing.T) {
	machine := func(epoch int64, state, phase, status, reason string) (m harness.Machine) {
		m.Status.Epoch, m.Status.State, m.Status.Host = epoch, state, "h"
		if phase != "" {
			m.Status.Migration = &harness.MigrationStatus{Phase: phase}
		}
		if reason != "" {
			m.Status.Conditions = []harness.Condition{{Type: "Migration", Status: status, Reason: reason, Message: "why"}}
		}
		return m
	}
	off := machine(1003, "Stopped", "", "True", "Succeeded")
	off.Spec.Power = "Off"
	for name, c := range map[string]struct {
		m       harness.Machine
		done    bool
		refused string
	}{
		"nothing yet":           {machine(1, "Running", "", "", ""), false, ""},
		"an earlier move":       {machine(1, "Running", "", "True", "Succeeded"), false, ""},
		"on its way":            {machine(1, "Running", "Preparing", "False", "Preparing"), false, ""},
		"refused":               {machine(1, "Running", "", "False", "Blocked"), false, "Blocked: why"},
		"given up":              {machine(1, "Running", "", "False", "RolledBack"), false, "RolledBack: why"},
		"starting":              {machine(1003, "Pending", "", "True", "Succeeded"), false, ""},
		"there":                 {machine(1003, "Running", "", "True", "Succeeded"), true, ""},
		"there, but not at end": {machine(1003, "Running", "SwitchingOver", "False", "SwitchingOver"), false, ""},
		"off, and there":        {off, true, ""},
	} {
		if done, refused := moved(c.m, 1); done != c.done || refused != c.refused {
			t.Errorf("%s: %v, %q; want %v, %q", name, done, refused, c.done, c.refused)
		}
	}
}

// What is printed can be typed.
func TestPrintedCommands(t *testing.T) {
	got := quote([]string{"patch", "machine", "web", "-p", selectorPatch(map[string]any{"matchLabels": map[string]any{"a/b": "cell-b"}})})
	if want := `patch machine web -p '{"spec":{"cellSelector":{"matchLabels":{"a/b":"cell-b"}}}}'`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := selectorPatch(nil); got != `{"spec":{"cellSelector":null}}` {
		t.Errorf("without a selector the patch is %s", got)
	}
}

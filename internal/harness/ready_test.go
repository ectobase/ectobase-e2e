// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func decodePods(t *testing.T, s string) []Pod {
	t.Helper()
	var l List[Pod]
	if err := json.Unmarshal([]byte(s), &l); err != nil {
		t.Fatal(err)
	}
	return l.Items
}

func TestPodStates(t *testing.T) {
	pods := decodePods(t, `{"items": [
	  {"metadata": {"name": "computelet-x", "uid": "u1"},
	   "status": {"phase": "Running", "conditions": [{"type": "Ready", "status": "True"}],
	              "containerStatuses": [{"name": "computelet", "ready": true, "restartCount": 2}],
	              "initContainerStatuses": [{"name": "init", "ready": true, "restartCount": 1}]}},
	  {"metadata": {"name": "cell-agent-y", "uid": "u2"},
	   "status": {"phase": "Running", "conditions": [{"type": "Ready", "status": "False"}],
	              "containerStatuses": [{"name": "cell-agent", "ready": false, "restartCount": 0}]}},
	  {"metadata": {"name": "job-z", "uid": "u3"}, "status": {"phase": "Succeeded"}},
	  {"metadata": {"name": "old", "uid": "u4", "deletionTimestamp": "2026-12-16T00:00:00Z"},
	   "status": {"phase": "Running", "conditions": [{"type": "Ready", "status": "True"}]}}
	]}`)
	snap, notReady := podStates("c/ns", pods)
	want := map[string]string{"c/ns/computelet-x": "u1/3", "c/ns/cell-agent-y": "u2/0", "c/ns/old": "u4/0"}
	if !reflect.DeepEqual(snap, want) {
		t.Errorf("snapshot = %v, want %v", snap, want)
	}
	if !reflect.DeepEqual(notReady, []string{"c/ns/cell-agent-y", "c/ns/old (deleting)"}) {
		t.Errorf("notReady = %v", notReady)
	}
}

func TestStability(t *testing.T) {
	t0 := time.Unix(1000, 0)
	s := stability{need: 30 * time.Second}
	a := map[string]string{"p": "u1/0"}
	b := map[string]string{"p": "u1/1"} // restarted
	steps := []struct {
		at       time.Duration
		snap     map[string]string
		notReady []string
		want     bool
	}{
		{0, a, []string{"p"}, false},     // not ready
		{5 * time.Second, a, nil, false}, // ready: the window starts
		{20 * time.Second, a, nil, false},
		{30 * time.Second, b, nil, false}, // a crash between polls: starts over
		{59 * time.Second, b, nil, false},
		{60 * time.Second, b, nil, true},                                            // 30 s unchanged and ready
		{61 * time.Second, map[string]string{"p": "u1/1", "q": "u9/0"}, nil, false}, // a new pod
	}
	for i, st := range steps {
		if got := s.observe(t0.Add(st.at), st.snap, st.notReady); got != st.want {
			t.Errorf("step %d (%v): observe = %v, want %v", i, st.at, got, st.want)
		}
	}
}

func TestStabilityRecordsTheLastChange(t *testing.T) {
	t0 := time.Unix(1000, 0)
	s := stability{need: 30 * time.Second}
	s.observe(t0, map[string]string{"p": "u1/0", "q": "u2/0", "r": "u3/0"}, nil)
	if s.change != nil {
		t.Errorf("first snapshot: change = %v, want none", s.change)
	}
	// p restarted, q was replaced, r was removed, n is new.
	s.observe(t0.Add(3*time.Second), map[string]string{"p": "u1/1", "q": "u9/0", "n": "u5/0"}, nil)
	want := []string{"n added (u5/0)", "p u1/0 -> u1/1", "q u2/0 -> u9/0", "r removed (was u3/0)"}
	if !reflect.DeepEqual(s.change, want) {
		t.Errorf("change = %v, want %v", s.change, want)
	}
	// A not-Ready read still counts as a snapshot for the diff.
	s.observe(t0.Add(6*time.Second), map[string]string{"p": "u1/2", "q": "u9/0", "n": "u5/0"}, []string{"p"})
	if want := []string{"p u1/1 -> u1/2"}; !reflect.DeepEqual(s.change, want) {
		t.Errorf("change = %v, want %v", s.change, want)
	}
	// An unchanged snapshot keeps the last change.
	s.observe(t0.Add(9*time.Second), map[string]string{"p": "u1/2", "q": "u9/0", "n": "u5/0"}, nil)
	if want := []string{"p u1/1 -> u1/2"}; !reflect.DeepEqual(s.change, want) {
		t.Errorf("change after no change = %v, want %v", s.change, want)
	}
}

func TestPodRemovedRestartsTheWindow(t *testing.T) {
	t0 := time.Unix(1000, 0)
	s := stability{need: 30 * time.Second}
	both := map[string]string{"p": "u1/0", "q": "u2/0"}
	if s.observe(t0, both, nil) {
		t.Fatal("ready at once")
	}
	if s.observe(t0.Add(20*time.Second), both, nil) {
		t.Fatal("ready after 20 s")
	}
	// q went away: the window starts over.
	onlyP := map[string]string{"p": "u1/0"}
	if s.observe(t0.Add(31*time.Second), onlyP, nil) {
		t.Error("ready right after a pod was removed")
	}
	if want := []string{"q removed (was u2/0)"}; !reflect.DeepEqual(s.change, want) {
		t.Errorf("change = %v, want %v", s.change, want)
	}
	if !s.observe(t0.Add(61*time.Second), onlyP, nil) {
		t.Error("not ready 30 s after the removal")
	}
}

func TestStableError(t *testing.T) {
	base := errors.New("waiting 5m0s for the pods: context deadline exceeded")
	cases := []struct {
		name     string
		notReady []string
		readOK   bool
		change   []string
		want     string
	}{
		{"not ready", []string{"c/ns/p"}, true, nil,
			"waiting 5m0s for the pods: context deadline exceeded; not Ready: c/ns/p"},
		{"not ready, then a failed read", []string{"c/ns/p"}, false, nil,
			"waiting 5m0s for the pods: context deadline exceeded; not Ready at the last successful read: c/ns/p"},
		{"changed", nil, true, []string{"c/ns/p u1/0 -> u1/1"},
			"waiting 5m0s for the pods: context deadline exceeded; the last change: c/ns/p u1/0 -> u1/1"},
		{"both", []string{"Host w"}, true, []string{"c/ns/q added (u2/0)"},
			"waiting 5m0s for the pods: context deadline exceeded; not Ready: Host w; the last change: c/ns/q added (u2/0)"},
		{"nothing known", nil, false, nil,
			"waiting 5m0s for the pods: context deadline exceeded"},
	}
	for _, c := range cases {
		err := stableError(base, c.notReady, c.readOK, c.change)
		if err.Error() != c.want {
			t.Errorf("%s: %q, want %q", c.name, err, c.want)
		}
		if !errors.Is(err, base) {
			t.Errorf("%s: does not wrap the wait's error", c.name)
		}
	}
}

func TestHostNotReady(t *testing.T) {
	var h Host
	if err := json.Unmarshal([]byte(`{"status": {"conditions": [{"type": "Ready", "status": "True", "reason": "Probed"}]}}`), &h); err != nil {
		t.Fatal(err)
	}
	if err := hostNotReady(h); err != nil {
		t.Errorf("a Ready Host: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"status": {"conditions": [{"type": "Ready", "status": "False", "reason": "ProbeFailed", "message": "evpn: connection refused"}]}}`), &h); err != nil {
		t.Fatal(err)
	}
	err := hostNotReady(h)
	if err == nil || !strings.Contains(err.Error(), "ProbeFailed") || !strings.Contains(err.Error(), "evpn: connection refused") {
		t.Errorf("a not-Ready Host: %v", err)
	}
	if err := hostNotReady(Host{}); err == nil || !strings.Contains(err.Error(), "no Ready condition") {
		t.Errorf("a Host without conditions: %v", err)
	}
}

func TestCellRoom(t *testing.T) {
	var cc ComputeCell
	if err := json.Unmarshal([]byte(`{"status": {"classes": [{"name": "e2e-small", "allocatable": 8, "allocated": 0}]}}`), &cc); err != nil {
		t.Fatal(err)
	}
	if n, err := cellRoom(cc, "e2e-small"); n != 8 || err != nil {
		t.Errorf("cellRoom = %d, %v; want 8, nil", n, err)
	}
	if err := json.Unmarshal([]byte(`{"status": {"classes": [{"name": "e2e-small", "allocatable": 0, "allocated": 4}, {"name": "big", "allocatable": 1, "allocated": 0}]}}`), &cc); err != nil {
		t.Fatal(err)
	}
	n, err := cellRoom(cc, "e2e-small")
	if n != 0 || err == nil || !strings.Contains(err.Error(), "e2e-small 0/4") || !strings.Contains(err.Error(), "big 1/0") {
		t.Errorf("cellRoom of a full cell = %d, %v", n, err)
	}
	if _, err := cellRoom(ComputeCell{}, "e2e-small"); err == nil || !strings.Contains(err.Error(), "no classes") {
		t.Errorf("cellRoom of a cell without classes: %v", err)
	}
}

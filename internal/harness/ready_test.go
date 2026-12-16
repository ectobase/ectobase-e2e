// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/json"
	"reflect"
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
	  {"metadata": {"name": "poollet-x", "uid": "u1"},
	   "status": {"phase": "Running", "conditions": [{"type": "Ready", "status": "True"}],
	              "containerStatuses": [{"name": "poollet", "ready": true, "restartCount": 2}],
	              "initContainerStatuses": [{"name": "init", "ready": true, "restartCount": 1}]}},
	  {"metadata": {"name": "broker-y", "uid": "u2"},
	   "status": {"phase": "Running", "conditions": [{"type": "Ready", "status": "False"}],
	              "containerStatuses": [{"name": "broker", "ready": false, "restartCount": 0}]}},
	  {"metadata": {"name": "job-z", "uid": "u3"}, "status": {"phase": "Succeeded"}},
	  {"metadata": {"name": "old", "uid": "u4", "deletionTimestamp": "2026-12-16T00:00:00Z"},
	   "status": {"phase": "Running", "conditions": [{"type": "Ready", "status": "True"}]}}
	]}`)
	snap, notReady := podStates("c/ns", pods)
	want := map[string]string{"c/ns/poollet-x": "u1/3", "c/ns/broker-y": "u2/0", "c/ns/old": "u4/0"}
	if !reflect.DeepEqual(snap, want) {
		t.Errorf("snapshot = %v, want %v", snap, want)
	}
	if !reflect.DeepEqual(notReady, []string{"c/ns/broker-y", "c/ns/old (deleting)"}) {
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

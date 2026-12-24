// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/bench"
)

// statesOf are samples a second apart, each a set of clients.
func statesOf(samples ...string) HolderStates {
	var s HolderStates
	for i, clients := range samples {
		s.Add(time.Unix(int64(i), 0), strings.Fields(clients), nil)
	}
	return s
}

func TestHolderStates(t *testing.T) {
	s := statesOf("a", "a", "b a", "a b", "", "b")
	s.Add(time.Unix(9, 0), nil, errors.New("no answer"))
	if s.Samples != 6 || s.Errors != 1 || len(s.States) != 4 {
		t.Fatalf("%+v; want 6 samples in 4 states and an error", s)
	}
	if first, last := s.Seen("a"); first != time.Unix(0, 0) || last != time.Unix(3, 0) {
		t.Errorf("a was seen from %v to %v, want second 0 to 3", first, last)
	}
	if first, last := s.Seen("c"); !first.IsZero() || !last.IsZero() {
		t.Errorf("c was seen from %v to %v", first, last)
	}
}

func TestSuccession(t *testing.T) {
	for name, c := range map[string]struct {
		s      HolderStates
		single bool
		want   string // "" passes
	}{
		"one after the other":             {statesOf("old", "", "new"), true, ""},
		"with no gap seen":                {statesOf("old", "new"), true, ""},
		"a third that only watches":       {statesOf("old", "old x", "x", "new x"), false, ""},
		"a third where one is allowed":    {statesOf("old", "old x", "", "new"), true, "2 clients at once"},
		"both at once":                    {statesOf("old", "new old", "new"), false, "the old and the new client at once"},
		"the old one is back":             {statesOf("old", "new", "", "old"), true, "back after the new one"},
		"the new one was never seen":      {statesOf("old", ""), true, "was seen"},
		"the old one was never seen":      {statesOf("new"), true, "was seen"},
		"nothing was sampled":             {HolderStates{LastError: "no answer"}, true, "no answer"},
		"only samples without any client": {statesOf("", ""), true, "was seen"},
	} {
		got := strings.Join(c.s.Succession("old", "new", c.single), "; ")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestHostClients(t *testing.T) {
	var found []bench.BlocklistedClient
	for _, a := range []string{"172.18.0.5:0/123", "172.18.255.200:6800/77", "172.18.255.200:0/4", "172.18.0.4:0/32", "cidr:172.18.255.200:0/24"} {
		found = append(found, bench.BlocklistedClient{BlocklistEntry: bench.BlocklistEntry{Addr: a}})
	}
	var got []string
	for _, c := range HostClients(found, "172.18.255.200") {
		got = append(got, c.Addr)
	}
	if want := "172.18.0.5:0/123 172.18.0.4:0/32 cidr:172.18.255.200:0/24"; strings.Join(got, " ") != want {
		t.Errorf("HostClients = %v, want %s", got, want)
	}
}

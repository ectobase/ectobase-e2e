// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/bench"
)

// HolderState is a set of clients (or devices) seen from First to Last.
type HolderState struct {
	Clients     []string `json:"clients"`
	First, Last time.Time
}

// HolderStates are the distinct states of one sampled set, in order: who maps
// a volume's image, who owns its lock, who watches it.
type HolderStates struct {
	Samples   int           `json:"samples"`
	Errors    int           `json:"errors"`
	LastError string        `json:"lastError,omitempty"`
	States    []HolderState `json:"states"`
}

// Add is a sample taken at at, or its error.
func (s *HolderStates) Add(at time.Time, clients []string, err error) {
	if err != nil {
		s.Errors++
		s.LastError = err.Error()
		return
	}
	s.Samples++
	slices.Sort(clients)
	if n := len(s.States); n > 0 && slices.Equal(s.States[n-1].Clients, clients) {
		s.States[n-1].Last = at
		return
	}
	s.States = append(s.States, HolderState{Clients: clients, First: at, Last: at})
}

// Seen is when client was seen first and last; both are zero if it never was.
func (s HolderStates) Seen(client string) (first, last time.Time) {
	for _, st := range s.States {
		if slices.Contains(st.Clients, client) {
			if first.IsZero() {
				first = st.First
			}
			last = st.Last
		}
	}
	return first, last
}

// Succession is what is wrong with s as the way of a volume from the client old to
// the client next: both must have been seen, never together, and old never
// again after next. With single, no sample may have more than one client.
func (s HolderStates) Succession(old, next string, single bool) []string {
	if s.Samples == 0 || len(s.States) == 0 {
		return []string{fmt.Sprintf("no sample (last error: %s)", s.LastError)}
	}
	var wrong []string
	sawOld, sawNext := false, false
	for _, st := range s.States {
		hasOld, hasNext := slices.Contains(st.Clients, old), slices.Contains(st.Clients, next)
		if hasOld && hasNext {
			wrong = append(wrong, fmt.Sprintf("the old and the new client at once: %+v", st))
		}
		if single && len(st.Clients) > 1 {
			wrong = append(wrong, fmt.Sprintf("%d clients at once: %+v", len(st.Clients), st))
		}
		if hasOld && sawNext {
			wrong = append(wrong, fmt.Sprintf("the old client is back after the new one: %+v", st))
		}
		sawOld, sawNext = sawOld || hasOld, sawNext || hasNext
	}
	if !sawOld || !sawNext {
		wrong = append(wrong, fmt.Sprintf("the old client %s was seen: %v, the new one %s: %v; states %+v", old, sawOld, next, sawNext, s.States))
	}
	return wrong
}

// HostClients are the entries of found that cut off a host or a client of one:
// all but those at cephIP, where only Ceph's own daemons are. An mgr that restarts
// has the clients of the one before it on the blocklist.
func HostClients(found []bench.BlocklistedClient, cephIP string) []bench.BlocklistedClient {
	var out []bench.BlocklistedClient
	for _, c := range found {
		at, _, _ := strings.Cut(c.Addr, "/")
		if a, err := netip.ParseAddrPort(at); err != nil || a.Addr().String() != cephIP {
			out = append(out, c)
		}
	}
	return out
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package guestload

import (
	"slices"
	"time"
)

// Gap is a time without an event (a tick, an acknowledged write, a reply),
// in milliseconds of the clock of the guest that saw it. StartMS counts from
// the start of that guest's program.
type Gap struct {
	StartMS float64 `json:"startMS"`
	MS      float64 `json:"ms"`
}

// keptGaps is how many of the longest gaps a report has. The second longest
// says how far the longest stands out from the noise.
const keptGaps = 5

// Gaps finds the longest times between events.
type Gaps struct {
	Events  int   `json:"events"`
	Longest []Gap `json:"longest"`
	// AfterLongest is how many events came at or after the end of the
	// longest gap.
	AfterLongest int `json:"afterLongest"`

	last time.Duration
}

// Add records an event at, counted from the start. The time from the start to
// the first event is no gap.
func (g *Gaps) Add(at time.Duration) {
	g.Events++
	g.AfterLongest++
	if g.Events > 1 {
		gap := Gap{StartMS: ms(g.last), MS: ms(at - g.last)}
		i, _ := slices.BinarySearchFunc(g.Longest, gap, func(a, b Gap) int {
			if a.MS >= b.MS {
				return -1
			}
			return 1
		})
		if i < keptGaps {
			if i == 0 {
				g.AfterLongest = 1
			}
			g.Longest = slices.Insert(g.Longest, i, gap)
			g.Longest = g.Longest[:min(len(g.Longest), keptGaps)]
		}
	}
	g.last = at
}

// Max is the longest gap in milliseconds, 0 without one.
func (g Gaps) Max() float64 {
	if len(g.Longest) == 0 {
		return 0
	}
	return g.Longest[0].MS
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// WriteReport is what the writer of one disk did.
type WriteReport struct {
	Device string `json:"device"`
	// Acked is how many records the disk acknowledged: exactly the records
	// 0 to Acked-1, as the writer waits for all it issued before it ends.
	Acked int `json:"acked"`
	// Error is the first failed write, which ended the writer.
	Error string `json:"error,omitempty"`
	// Full says that the disk had no room for more records.
	Full bool `json:"full,omitempty"`
	// Acks are the times between acknowledged writes; SlowestMS is the
	// longest that one write took.
	Acks      Gaps    `json:"acks"`
	SlowestMS float64 `json:"slowestMS"`
}

// LoadReport is what `e2e-guest stop` prints of the guest that moves.
type LoadReport struct {
	Ticks  Gaps          `json:"ticks"`
	Writes []WriteReport `json:"writes"`
}

// ProbeReport is what `e2e-guest stop` prints of the peer.
type ProbeReport struct {
	Sent     int `json:"sent"`
	Received int `json:"received"`
	// LongestLost is the longest run of probes without an answer.
	LongestLost int `json:"longestLost"`
	// Replies are the times between answers as the peer saw them arrive.
	Replies      Gaps    `json:"replies"`
	SlowestRTTMS float64 `json:"slowestRTTMS"`
}

// Load is how a writer writes.
type Load struct {
	// Depth is how many writes are in flight, Every the time between two
	// starts (0: as fast as they are acknowledged).
	Depth int
	Every time.Duration
}

// Loads are the benchmark's write loads.
var Loads = map[string]Load{
	"light": {Depth: 1, Every: 10 * time.Millisecond},
	"heavy": {Depth: 32},
}

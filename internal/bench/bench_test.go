// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package bench

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestQuantile(t *testing.T) {
	xs := []float64{4, 1, 3, 2, 5}
	for q, want := range map[float64]float64{0: 1, 0.5: 3, 0.95: 4.8, 1: 5} {
		if got := Quantile(xs, q); math.Abs(got-want) > 1e-9 {
			t.Errorf("Quantile(%v) = %v, want %v", q, got, want)
		}
	}
	if !math.IsNaN(Quantile(nil, 0.5)) {
		t.Error("a quantile of nothing is a number")
	}
}

func TestSetParts(t *testing.T) {
	at := time.Unix(100, 0)
	r := Run{Timeline: map[string]time.Time{StepSourcePaused: at, StepSwitching: at.Add(250 * time.Millisecond)}}
	r.SetParts()
	if len(r.Parts) != 1 || r.Parts["pause-to-switch"] != 250 {
		t.Errorf("Parts = %v", r.Parts)
	}
}

func set(n int, scale float64) []Run {
	var runs []Run
	for i := range n {
		runs = append(runs, Run{Case: "c", Round: i, PauseMS: scale * float64(4000+i%50)})
	}
	return runs
}

func TestCompare(t *testing.T) {
	base := set(60, 1)
	for name, c := range map[string]struct {
		now          []Run
		want, forbid string
	}{
		"the same":       {set(60, 1), "met", "missed"},
		"30 % slower":    {set(60, 1.3), "missed", "met"},
		"15 % slower":    {set(60, 1.15), "missed", ""},
		"nothing usable": {[]Run{{Case: "c", Problems: []string{"rolled back"}}}, "nothing to compare", ""},
	} {
		var out strings.Builder
		Compare(&out, base, c.now)
		if s := out.String(); !strings.Contains(s, c.want) || c.forbid != "" && strings.Contains(s, c.forbid) {
			t.Errorf("%s:\n%s", name, s)
		}
	}
	lossy := set(60, 1)
	lossy[3].Writes = []Writes{{Device: "/dev/vda", Acked: 9, Lost: 2}}
	lossy[4].BlocklistAdded = []BlocklistEntry{{Addr: "10.0.0.1:0/1"}}
	var out strings.Builder
	Compare(&out, base, lossy)
	for _, want := range []string{"round 3 misses a target: 2 lost writes on /dev/vda", "round 4 misses a target: 1 blocklist entries left"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}

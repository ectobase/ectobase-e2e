// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package bench

import (
	"math"
	"slices"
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

// Both providers' logs show the same steps: the comparison reads the old one and
// the new one.
func TestLogSteps(t *testing.T) {
	provider := func(msg string) string {
		return `{"level":"info","logger":"rbdruntime","msg":"` + msg + `","volume":"v"}`
	}
	for name, lines := range map[string][]string{
		"cuts the source off": {provider("writer handoff"), provider("writer handoff done: the target may write")},
		"the source lets go":  {provider("the host let go"), provider("promoted: the target may write")},
	} {
		for i, s := range ProviderSteps {
			for j, l := range lines {
				if s.Shows(l) != (i == j) {
					t.Errorf("%s: %s shown by %s: %v", name, s.Step, l, s.Shows(l))
				}
			}
		}
	}
	for _, other := range []string{"advertising the writer handoff (experimental): volumes of the pool may migrate live",
		"released a writer handoff's fence obligations: holder-released by core", "released fence obligations on the host's word"} {
		if slices.ContainsFunc(ProviderSteps, func(s LogStep) bool { return s.Shows(provider(other)) }) {
			t.Errorf("a step is shown by %q", other)
		}
	}
	mapped := `level=INFO msg="mapped the target read-write and exclusive" attachment=a`
	device := `level=INFO msg="promoted the migration target: its device is over the exclusive read-write mapping" attachment=a`
	if m, d := PluginSteps[0], PluginSteps[1]; !m.Shows(mapped) || m.Shows(device) || !d.Shows(device) || d.Shows(mapped) {
		t.Error("the plugin's steps are not told apart")
	}
}

func set(n int, scale float64) []Run {
	var runs []Run
	for i := range n {
		runs = append(runs, Run{Case: "c", Round: i, PauseMS: scale * float64(4000+i%50)})
	}
	return runs
}

func TestEnvironments(t *testing.T) {
	runs := append(set(30, 1), set(30, 2)...)
	for i := range runs {
		runs[i].Environment = map[bool]string{true: "1-old", false: "2-new"}[i < 30]
	}
	var out strings.Builder
	Environments(&out, runs)
	if s := out.String(); strings.Count(s, "\n") != 3 || !strings.Contains(s, "1-old") || !strings.Contains(s, "2-new") {
		t.Errorf("want one line for each of the two environments:\n%s", s)
	}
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

// A cut-off is one problem that names every volume, and the run is counted but not measured.
func TestCutOff(t *testing.T) {
	runs := set(3, 1)
	if runs[0].OnlyCutOff() {
		t.Error("a good run failed by a cut-off")
	}
	r := &runs[1]
	r.Volumes, r.PauseMS = 24, 99999
	want := "the source did not let go of 2 of 24 volumes in time and was cut off from them: data-1, data-3"
	if got := r.SetCutOff([]string{"data-1", "data-3"}); got != want || !slices.Equal(r.Problems, []string{want}) {
		t.Errorf("SetCutOff = %q, problems %q; want %q", got, r.Problems, want)
	}
	if !r.OnlyCutOff() {
		t.Error("the run failed by more than the cut-off")
	}
	var out strings.Builder
	Report(&out, runs)
	if s := out.String(); !strings.Contains(s, "3 migrations, 1 with problems") || strings.Contains(s, "99999") {
		t.Errorf("the run is not counted, or it is measured:\n%s", s)
	}
	r.Problems = append(r.Problems, "the guest rebooted")
	if r.OnlyCutOff() {
		t.Error("a guest that rebooted is taken for a cut-off alone")
	}
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSuiteRuleDeletes(t *testing.T) {
	out := `-P INPUT ACCEPT
-P FORWARD ACCEPT
-P OUTPUT ACCEPT
-N KUBE-FIREWALL
-A INPUT -s 172.18.0.3/32 -m comment --comment ectobase-e2e-partition -j DROP
-A INPUT -j KUBE-FIREWALL
-A OUTPUT -d 172.18.0.3/32 -m comment --comment ectobase-e2e-partition -j DROP
-A KUBE-FIREWALL -m comment --comment "kubernetes firewall for dropping marked packets" -j DROP
-A OUTPUT -m comment --comment other-ectobase-e2e -j ACCEPT
`
	got := suiteRuleDeletes(out)
	want := [][]string{
		{"-D", "INPUT", "-s", "172.18.0.3/32", "-m", "comment", "--comment", "ectobase-e2e-partition", "-j", "DROP"},
		{"-D", "OUTPUT", "-d", "172.18.0.3/32", "-m", "comment", "--comment", "ectobase-e2e-partition", "-j", "DROP"},
	}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("suiteRuleDeletes =\n%q\nwant\n%q", got, want)
	}
}

// DownTimeout, the budget callers give Down, covers every step's limit
// and the final check: a step never runs out of the caller's time first.
func TestDownTimeoutCoversItsSteps(t *testing.T) {
	steps := downSteps(&Env{}, nil)
	sum := verifyLimit
	for _, s := range steps {
		sum += s.limit
	}
	if len(steps) != 9 || sum >= DownTimeout {
		t.Fatalf("%d steps whose limits and the check's sum to %v; want 9, less than DownTimeout %v", len(steps), sum, DownTimeout)
	}
}

func TestRemoveImageTemps(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, d := range []string{
		filepath.Join(a, imagesTempPrefix+"1"), filepath.Join(a, imagesTempPrefix+"2", "sub"),
		filepath.Join(b, imagesTempPrefix+"3"), filepath.Join(a, "other"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeImageTemps(a, b, a); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(a, "*"))
	right, _ := filepath.Glob(filepath.Join(b, "*"))
	if len(left) != 1 || filepath.Base(left[0]) != "other" || len(right) != 0 {
		t.Errorf("left %v and %v; want only %s/other", left, right, a)
	}
}

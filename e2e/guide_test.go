// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/guide"
	"github.com/ectobase/ectobase-e2e/internal/kubeconfig"
)

// TestGuide runs every command of the pages below docs/try (guide.Pages), but for the few marked
// not-tested, and compares what they print with the page. Each page has a shell of its own, as a reader may
// begin with any of them. make demo-test runs it: it needs the environment of make demo-up, and
// ectoctl and ectoctl-demo of the dev shell. The contexts are in a kubeconfig of its own. After a failure nothing is cleaned up, for a look at it.
func TestGuide(t *testing.T) {
	parts, err := guide.Load(env.Repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("ectoctl"); err != nil {
		t.Fatalf("%v: the pinned core has none. Enter the dev shell with one that has it, or run hack/ci.sh DIR guide", err)
	}
	contexts, err := env.DemoContexts()
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(t.TempDir(), "kubeconfig")
	if _, err := kubeconfig.Add([]string{config}, contexts); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", config)
	for _, p := range parts {
		if !t.Run(strings.TrimSuffix(filepath.Base(p.File), ".md"), func(t *testing.T) { runPart(t, p) }) {
			t.Fatal("the pages after this one are left out: it left something behind")
		}
	}
}

func runPart(t *testing.T, p guide.Part) {
	s, err := guide.NewShell(ctx, env.Repo, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	for _, b := range p.Blocks {
		if b.NotTested {
			continue
		}
		start := time.Now()
		out, err := s.Run(ctx, b)
		t.Logf("%s:%d (%s)\n%s\n--- it printed:\n%s", p.File, b.Line, time.Since(start).Round(time.Second), b.Code, out)
		if err != nil {
			t.Fatalf("%s:%d: %v\n--- the page says:\n%s", p.File, b.Line, err, b.Want)
		}
	}
}

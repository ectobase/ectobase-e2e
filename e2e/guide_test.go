// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/guide"
)

// TestGuide runs every command of docs/guide.md, but for the few marked not-tested, and
// compares what they print with the guide. Each part has a shell of its own, as a reader may
// begin with any of them. make demo-test runs it: it needs the environment of make demo-up
// and its bin/demo. After a failure nothing is cleaned up, for a look at it.
func TestGuide(t *testing.T) {
	md, err := os.ReadFile(filepath.Join(env.Repo, "docs", "guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	parts, err := guide.Parse(string(md))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range parts {
		if !t.Run(p.Title, func(t *testing.T) { runPart(t, p) }) {
			t.Fatal("the parts after this one are left out: it left something behind")
		}
	}
}

func runPart(t *testing.T, p guide.Part) {
	s, err := guide.NewShell(ctx, env.Repo, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if out, err := s.Run(ctx, guide.Block{Code: ". hack/demo-env.sh"}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, b := range p.Blocks {
		if b.NotTested {
			continue
		}
		start := time.Now()
		out, err := s.Run(ctx, b)
		t.Logf("docs/guide.md:%d (%s)\n%s\n--- it printed:\n%s", b.Line, time.Since(start).Round(time.Second), b.Code, out)
		if err != nil {
			t.Fatalf("docs/guide.md:%d: %v\n--- the guide says:\n%s", b.Line, err, b.Want)
		}
	}
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const small = "---\ntitle: x\n---\n\n# Title\n\n```mermaid\nx\n```\n\n```sh\nA=1\necho $A\n```\n\nYou see:\n\n```text\n1\n```\n\n``` { .sh .not-tested }\nmake x\n```\n"

func TestParse(t *testing.T) {
	blocks, err := Parse(small)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 {
		t.Fatalf("got %+v", blocks)
	}
	if b := blocks[0]; b != (Block{Line: 12, Code: "A=1\necho $A", Want: "1"}) {
		t.Errorf("the first block is %+v", b)
	}
	if b := blocks[1]; !b.NotTested || b.Want != "" {
		t.Errorf("the second block is %+v", b)
	}
}

func TestParseRefuses(t *testing.T) {
	for name, md := range map[string]string{
		"an unknown block":         "```yaml\na: 1\n```\n",
		"a block without a kind":   "```\na\n```\n",
		"a block without an end":   "```sh\ntrue\n",
		"a block inside another":   "```sh\ntrue\n```text\n```\n",
		"an empty block":           "```sh\n```\n",
		"an indented block":        "- a\n  ```sh\n  true\n  ```\n",
		"output of nothing":        "```text\na\n```\n",
		"a block marked otherwise": "```sh not-tested\ntrue\n```\n",
		"two outputs of one block": "```sh\ntrue\n```\n```text\na\n```\n```text\nb\n```\n",
	} {
		if blocks, err := Parse(md); err == nil {
			t.Errorf("%s: got %+v, want an error", name, blocks)
		}
	}
}

func TestMatch(t *testing.T) {
	table := "NAME   STATE     HOST                   AGE\nweb    Running   ectobase-e2e-worker3   2m11s\n"
	for _, tc := range []struct {
		name, want, output string
		ok                 bool
	}{
		{"nothing is said", "", table, true},
		{"the same but for the numbers", "NAME STATE HOST AGE\nweb Running ectobase-e2e-worker2 14s", table, true},
		{"one line of it", "web Running ectobase-e2e-worker2 14s", table, true},
		{"the lines in another order", "web Running x2 1s\nNAME STATE HOST AGE", table, false},
		{"another word", "web Stopped ectobase-e2e-worker2 14s", table, false},
		{"a word less", "web Running 14s", table, false},
		{"a word more", "web Running ectobase-e2e-worker2 cell-a 14s", table, false},
		{"any words", "web … 14s", table, true},
		{"any words at the end", "web Running …", table, true},
		{"no words", "web Running … ectobase-e2e-worker2 14s …", table, true},
		{"any lines", "NAME STATE HOST AGE\n…\nweb …", table, true},
		{"a number for a word", "NAME STATE 5 AGE", table, false},
		{"a line twice", "web …\nweb …", table, false},
	} {
		if err := Match(tc.want, tc.output); (err == nil) != tc.ok {
			t.Errorf("%s: got %v, want a match: %v", tc.name, err, tc.ok)
		}
	}
}

func TestRepeats(t *testing.T) {
	for code, want := range map[string]bool{
		"kubectl get machines": true,
		"kubectl --context cell-a get hosts\nkubectl describe machine web": true,
		"kubectl -n x get pods":                      true,
		"kubectl delete machine web":                 false,
		"kubectl get machines | grep web":            false,
		"A=$(kubectl get machines)":                  false,
		"kubectl get machines\nkubectl apply -f x":   false,
		"kubectl --context cell-a delete host get":   false,
		"kubectl get machines; kubectl delete x get": false,
		"ectoctl status web":                         true,
		"ectoctl --context x host list":              true,
		"ectoctl cell drain list":                    false,
		"ectoctl start status":                       false,
	} {
		if got := (Block{Code: code, Want: "x"}).Repeats(); got != want {
			t.Errorf("%q: got %v", code, got)
		}
	}
	if (Block{Code: "kubectl get machines"}).Repeats() {
		t.Error("a block whose output nobody compares is repeated")
	}
}

func shell(t *testing.T) *Shell {
	t.Helper()
	s, err := NewShell(t.Context(), t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Patience, s.Pause = 0, 0
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestShell(t *testing.T) {
	s := shell(t)
	for _, b := range []Block{
		{Code: "A=one\nf() { echo \"$A $1\"; }"},
		{Code: "f 5\necho more >&2", Want: "one 7\nmore"},
		{Code: "cat", Want: ""}, // nothing on the standard input
		{Code: "false || echo fallback\nif false; then echo no; fi", Want: "fallback"},
		{Code: "echo 'Error: it is so'; false", Want: "Error: it is …"},
		{Code: "echo $A", Want: "one"},
	} {
		if out, err := s.Run(t.Context(), b); err != nil {
			t.Fatalf("%q: %v\n%s", b.Code, err, out)
		}
	}
	if _, err := s.Run(t.Context(), Block{Code: "true", Want: "Error: it is so"}); err == nil {
		t.Error("commands that should fail did not, and nobody noticed")
	}
	if _, err := s.Run(t.Context(), Block{Code: "echo a", Want: "b"}); err == nil {
		t.Error("the wrong output passed")
	}
}

func TestShellStopsAtAFailure(t *testing.T) {
	for _, code := range []string{"false\necho after", "echo before; A=$(false); echo after", "nonesuch-command\necho after", "exit 3"} {
		out, err := shell(t).Run(t.Context(), Block{Code: code})
		if err == nil || strings.Contains(out, "after") {
			t.Errorf("%q: got %v and %q, want an error at the first failure", code, err, out)
		}
	}
}

// A block that only looks is repeated until it shows what the guide says.
func TestShellRepeats(t *testing.T) {
	s := shell(t)
	bin := t.TempDir()
	kubectl := "#!/bin/sh\necho x >>" + bin + "/calls\n[ $(wc -l <" + bin + "/calls) -ge 3 ] || exit 1\necho web Running\n"
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(kubectl), 0o700); err != nil { //nolint:gosec // a program
		t.Fatal(err)
	}
	if _, err := s.Run(t.Context(), Block{Code: "PATH=" + bin + ":$PATH"}); err != nil {
		t.Fatal(err)
	}
	look := Block{Code: "kubectl get machines", Want: "web Running"}
	if _, err := s.Run(t.Context(), look); err == nil {
		t.Error("without patience the first failure passed")
	}
	s.Patience = 1 << 40
	if out, err := s.Run(t.Context(), look); err != nil {
		t.Errorf("got %v\n%s", err, out)
	}
}

// untested are the blocks of the pages that TestGuide leaves out, all of them: the
// environment is there before it and goes after it, and nobody types on its console.
var untested = []string{
	"git clone https://github.com/ectobase/ectobase-e2e\ncd ectobase-e2e\nnix develop",
	"make demo-up",
	"ectoctl demo console web",
	"make demo-down",
	"hack/cleanup-host.sh",
	"docker images 'localhost/ectobase-e2e/*'",
	"nix-collect-garbage",
}

const root = "../.."

// The pages themselves: what can be said of them without an environment.
func TestThePages(t *testing.T) {
	parts, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	all := ""
	var skipped []string
	for _, p := range parts {
		for _, b := range p.Blocks {
			all += b.Code + "\n"
			if b.NotTested {
				skipped = append(skipped, b.Code)
			}
			c := exec.Command("bash", "-n")
			c.Stdin = strings.NewReader(b.Code)
			if out, err := c.CombinedOutput(); err != nil {
				t.Errorf("%s:%d: %v\n%s", p.File, b.Line, err, out)
			}
			if strings.HasPrefix(b.Code, "#") || strings.Contains(b.Code, "\n#") {
				t.Errorf("%s:%d: a comment, which zsh does not take in a terminal", p.File, b.Line)
			}
		}
	}
	if !slices.Equal(skipped, untested) {
		t.Errorf("the blocks that are not tested are %q, want %q", skipped, untested)
	}
	used := map[string]bool{}
	for _, f := range regexp.MustCompile(`examples/[a-z-]+\.yaml`).FindAllString(all, -1) {
		used[f] = true
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Error(err)
		}
	}
	files, err := filepath.Glob(root + "/examples/*")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f = "examples/" + filepath.Base(f); !used[f] {
			t.Errorf("no page uses %s", f)
		}
	}
}

// Every page beside Pages says of each command that it is not tested.
func TestTheOtherPages(t *testing.T) {
	files, err := filepath.Glob(root + "/docs/try/*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		page := "docs/try/" + filepath.Base(f)
		if slices.Contains(Pages, page) {
			continue
		}
		md, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		blocks, err := Parse(string(md))
		if err != nil {
			t.Errorf("%s: %v", page, err)
		}
		for _, b := range blocks {
			if !b.NotTested {
				t.Errorf("%s:%d: a command that looks tested, but the page is not in Pages", page, b.Line)
			}
		}
	}
}

// The site shows the pages in the order in which they run.
func TestTheOrder(t *testing.T) {
	toml, err := os.ReadFile(root + "/zensical.toml")
	if err != nil {
		t.Fatal(err)
	}
	last := 0
	for _, p := range Pages {
		at := strings.Index(string(toml), `"`+strings.TrimPrefix(p, "docs/")+`"`)
		if at < last {
			t.Errorf("%s is not in the navigation of zensical.toml, or not where it runs", p)
		}
		last = max(last, at)
	}
}

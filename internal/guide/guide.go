// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package guide reads the pages of the site that take a reader through the environment (Pages,
// below docs/try), runs their commands and compares what they print with what the pages say
// (TestGuide in e2e/guide_test.go), so that they stay true.
//
// In a page a block ```sh is run, and a block ```text after it is what it prints.
// "``` { .sh .not-tested }" is for a person only, and a ```mermaid block a picture.
package guide

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// Pages are the pages with commands, in the order in which they run. Each begins and ends without
// a VM, so that a reader may take any of them.
var Pages = []string{
	"docs/try/start.md",
	"docs/try/first-vm.md",
	"docs/try/disks.md",
	"docs/try/move.md",
	"docs/try/maintenance.md",
	"docs/try/lose-a-host.md",
	"docs/try/lose-a-cell.md",
	"docs/try/inside.md",
	"docs/try/remove.md",
}

// Part is one page. Its blocks run in one shell.
type Part struct {
	File   string // from the root of the repository
	Blocks []Block
}

// Block is one block of commands and what the page says that they print.
type Block struct {
	Line      int // of the page, where the code begins
	Code      string
	NotTested bool
	Want      string // "" if the page shows nothing
}

// Load reads the Pages of the repository at root.
func Load(root string) ([]Part, error) {
	parts := make([]Part, 0, len(Pages))
	for _, f := range Pages {
		md, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			return nil, err
		}
		blocks, err := Parse(string(md))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		parts = append(parts, Part{File: f, Blocks: blocks})
	}
	return parts, nil
}

// notTested is the info string of a block that is for a person only. It is in the form of an
// attribute list, which both the site and GitHub take.
const notTested = "{ .sh .not-tested }"

// Parse reads a page. It refuses a block that is neither commands nor their output, so
// that none is left out unseen.
func Parse(md string) ([]Block, error) {
	var blocks []Block
	var fence, body []string // the open block's info string, and its lines
	start := 0
	free := false // the last block of commands has no output yet
	for i, l := range strings.Split(md, "\n") {
		n := i + 1
		info, isFence := strings.CutPrefix(l, "```")
		switch {
		case fence != nil && !isFence:
			body = append(body, l)
		case fence != nil && info != "":
			return nil, fmt.Errorf("line %d: a block begins inside the one of line %d", n, start-1)
		case fence != nil:
			text, kind := strings.Join(body, "\n"), strings.Join(fence, " ")
			fence, body = nil, nil
			if kind == "mermaid" {
				continue
			}
			switch {
			case strings.TrimSpace(text) == "":
				return nil, fmt.Errorf("line %d: the block is empty", start)
			case kind == "sh", kind == notTested:
				blocks = append(blocks, Block{Line: start, Code: text, NotTested: kind != "sh"})
				free = true
			case kind == "text" && free:
				blocks[len(blocks)-1].Want = text
				free = false
			case kind == "text":
				return nil, fmt.Errorf("line %d: there are no commands that print this", start)
			default:
				return nil, fmt.Errorf("line %d: a block is sh, %s, text or mermaid, not %q", start-1, notTested, kind)
			}
		case isFence:
			fence, start = append([]string{}, strings.Fields(info)...), n+1
		case strings.HasPrefix(strings.TrimSpace(l), "```"):
			return nil, fmt.Errorf("line %d: an indented block: it would not be seen", n)
		}
	}
	if fence != nil {
		return nil, fmt.Errorf("line %d: the block does not end", start-1)
	}
	return blocks, nil
}

// Fails reports whether the page shows that the commands fail.
func (b Block) Fails() bool {
	return strings.HasPrefix(b.Want, "Error") || strings.HasPrefix(b.Want, "error:")
}

// looks are the commands that only look.
var looks = []string{"kubectl get ", "kubectl describe ", "ectoctl status ", "ectoctl cell list ", "ectoctl host list "}

// Repeats reports whether b only looks: every line is one of looks. A person
// looks again if it is not there yet, and so does the test.
func (b Block) Repeats() bool {
	if b.Want == "" || b.Fails() {
		return false
	}
	for l := range strings.Lines(b.Code) {
		f := strings.Fields(l)
		for len(f) > 2 && (f[1] == "--context" || f[1] == "-n") {
			f = slices.Delete(f, 1, 3)
		}
		line := strings.Join(f, " ") + " "
		if strings.ContainsAny(l, "|;&>\\") || !slices.ContainsFunc(looks, func(look string) bool { return strings.HasPrefix(line, look) }) {
			return false
		}
	}
	return true
}

// Match compares output with want loosely, and says what is missing. Every line of want has to
// be there, in this order; other lines may stand between them. Words are compared, not the
// space between them. A word with a digit stands for every word with a digit, for
// addresses, ages and epochs change. An … stands for any words, also none, and as a
// line of its own for any lines.
func Match(want, output string) error {
	rest := strings.Split(output, "\n")
next:
	for l := range strings.Lines(want) {
		w := strings.Fields(l)
		if len(w) == 0 || len(w) == 1 && w[0] == "…" {
			continue
		}
		for i, have := range rest {
			if matchWords(w, strings.Fields(have)) {
				rest = rest[i+1:]
				continue next
			}
		}
		return fmt.Errorf("no line like %q where the page has it", strings.TrimSpace(l))
	}
	return nil
}

func matchWords(want, have []string) bool {
	if len(want) == 0 {
		return len(have) == 0
	}
	if want[0] == "…" {
		for i := range len(have) + 1 {
			if matchWords(want[1:], have[i:]) {
				return true
			}
		}
		return false
	}
	return len(have) > 0 && matchWord(want[0], have[0]) && matchWords(want[1:], have[1:])
}

func matchWord(want, have string) bool {
	return want == have || strings.ContainsFunc(want, unicode.IsDigit) && strings.ContainsFunc(have, unicode.IsDigit)
}

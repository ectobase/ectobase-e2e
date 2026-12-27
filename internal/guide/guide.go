// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package guide reads docs/guide.md, runs its commands and compares what they print with
// what the guide says (TestGuide in e2e/guide_test.go), so that the guide stays true.
//
// The guide has parts ("## Part 1: ..."). In them a block ```sh is run, and a block ```text
// after it is what it prints. "```sh not-tested" is for a person only, and a ```mermaid block a
// picture.
package guide

import (
	"fmt"
	"strings"
	"unicode"
)

// Part is one part of the guide. Its blocks run in one shell.
type Part struct {
	Title  string
	Blocks []Block
}

// Block is one block of commands and what the guide says that they print.
type Block struct {
	Line      int // of the guide, where the code begins
	Code      string
	NotTested bool
	Want      string // "" if the guide shows nothing
}

const partPrefix = "## Part "

// Parse reads the guide. It refuses a block that is neither commands nor their output, so
// that none is left out unseen.
func Parse(md string) ([]Part, error) {
	var parts []Part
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
			if len(parts) == 0 {
				return nil, fmt.Errorf("line %d: a block before the first part", start-1)
			}
			blocks := &parts[len(parts)-1].Blocks
			switch {
			case strings.TrimSpace(text) == "":
				return nil, fmt.Errorf("line %d: the block is empty", start)
			case kind == "sh", kind == "sh not-tested":
				*blocks = append(*blocks, Block{Line: start, Code: text, NotTested: kind != "sh"})
				free = true
			case kind == "text" && free:
				(*blocks)[len(*blocks)-1].Want = text
				free = false
			case kind == "text":
				return nil, fmt.Errorf("line %d: there are no commands that print this", start)
			default:
				return nil, fmt.Errorf("line %d: a block is sh, sh not-tested, text or mermaid, not %q", start-1, kind)
			}
		case isFence:
			fence, start = append([]string{}, strings.Fields(info)...), n+1
		case strings.HasPrefix(strings.TrimSpace(l), "```"):
			return nil, fmt.Errorf("line %d: an indented block: it would not be seen", n)
		case strings.HasPrefix(l, partPrefix):
			parts = append(parts, Part{Title: strings.TrimPrefix(l, "## ")})
			free = false
		}
	}
	if fence != nil {
		return nil, fmt.Errorf("line %d: the block does not end", start-1)
	}
	return parts, nil
}

// Fails reports whether the guide shows that the commands fail.
func (b Block) Fails() bool {
	return strings.HasPrefix(b.Want, "Error") || strings.HasPrefix(b.Want, "error:")
}

// Repeats reports whether b only looks: every line is a kubectl get or describe. A person
// looks again if it is not there yet, and so does the test.
func (b Block) Repeats() bool {
	if b.Want == "" || b.Fails() {
		return false
	}
	for l := range strings.Lines(b.Code) {
		f := strings.Fields(l)
		if len(f) == 0 || f[0] != "kubectl" || strings.ContainsAny(l, "|;&>\\") {
			return false
		}
		f = f[1:]
		for len(f) > 1 && (f[0] == "--context" || f[0] == "-n") {
			f = f[2:]
		}
		if len(f) == 0 || f[0] != "get" && f[0] != "describe" {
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
		return fmt.Errorf("no line like %q where the guide has it", strings.TrimSpace(l))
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

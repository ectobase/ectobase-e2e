// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

// journalOf builds n records as the guest's writer does, and its end.
func journalOf(n int) ([]string, JournalEnd) {
	prev, list := "0", ""
	var recs []string
	for i := range n {
		l := fmt.Sprintf("%d %d.50 77 b00t %s", i, 10+i, prev)
		sum := sha256.Sum256([]byte(l + "\n"))
		prev = hex.EncodeToString(sum[:])
		line := l + " " + prev + "\n"
		list += line
		recs = append(recs, line+strings.Repeat("\x00", journalRecord-len(line)))
	}
	sum := sha256.Sum256([]byte(list))
	return append(recs, strings.Repeat("\x00", journalRecord)), JournalEnd{Records: n, Hash: hex.EncodeToString(sum[:])}
}

func TestCheckJournal(t *testing.T) {
	recs, end := journalOf(5)
	entries, err := CheckJournal(strings.Join(recs, ""), end)
	if err != nil || len(entries) != 5 || entries[4] != (JournalEntry{Seq: 4, Uptime: 14.5, PID: 77, BootID: "b00t"}) {
		t.Fatalf("an intact journal: %+v, %v", entries, err)
	}
	zero := strings.Repeat("\x00", journalRecord)
	for name, change := range map[string]func([]string){
		"a lost record":           func(r []string) { r[2] = zero },
		"a stale record":          func(r []string) { r[3] = r[2] },
		"a changed record":        func(r []string) { r[2] = strings.Replace(r[2], "12.50", "12.51", 1) },
		"an unacknowledged write": func(r []string) { r[5] = r[4] },
		"a lost last record":      func(r []string) { r[4] = zero },
	} {
		got, _ := journalOf(5)
		change(got)
		if _, err := CheckJournal(strings.Join(got, ""), end); err == nil {
			t.Errorf("%s passes", name)
		}
	}
	// A whole chain, but not the one the guest remembers.
	other := end
	other.Hash = strings.Repeat("0", 64)
	if _, err := CheckJournal(strings.Join(recs, ""), other); err == nil {
		t.Error("a chain the guest did not write passes")
	}
	if _, err := CheckJournal(strings.Join(recs[:5], ""), end); err == nil {
		t.Error("a short read passes")
	}
}

func TestJournalScripts(t *testing.T) {
	// The console takes one line, of a bounded length (cmd/e2e-console).
	for _, s := range append(StartJournalScripts(), JournalProgressScript, StopJournalScript) {
		if strings.ContainsAny(s, "\n\r\t") || len(s) > 800 {
			t.Errorf("not a console line (%d bytes): %q", len(s), s)
		}
	}
	for _, s := range []string{journalWriter, journalTicker} {
		if _, err := Run(t.Context(), "sh", "-n", "-c", s); err != nil {
			t.Errorf("the guest script does not parse: %v", err)
		}
	}
	end, err := ParseJournalEnd("812 abc 500 0 0.31\n")
	if err != nil || end != (JournalEnd{Records: 812, Hash: "abc", Ticks: 500, LongestPause: 0.31}) {
		t.Errorf("ParseJournalEnd = %+v, %v", end, err)
	}
	if _, err := ParseJournalEnd("812 abc"); err == nil {
		t.Error("a short end parses")
	}
}

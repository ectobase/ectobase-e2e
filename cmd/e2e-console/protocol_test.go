// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
)

func TestTypedLinesHoldNoMarker(t *testing.T) {
	for _, line := range []string{readyLine("abc"), commandLine("true", "abc")} {
		for _, m := range []string{"E2ERabc", "E2EBabc", "E2EEabc"} {
			if strings.Contains(line, m) {
				t.Errorf("the typed line %q holds the marker %q: its echo would end the wait", line, m)
			}
		}
	}
}

func TestCommandLineReadsNoConsoleInput(t *testing.T) {
	if got := commandLine("cat", "abc"); !strings.Contains(got, "( cat ) </dev/null;") {
		t.Errorf("commandLine = %q; want the command in a subshell reading /dev/null", got)
	}
}

func TestIsReady(t *testing.T) {
	typed := readyLine("abc") + "\r\n"
	if isReady(typed, "abc") {
		t.Error("the echo of the ready line counts as ready")
	}
	if !isReady(typed+"E2ERabc\r\n", "abc") {
		t.Error("the ready marker is not seen")
	}
	if isReady(typed+"E2ERzzz\r\n", "abc") {
		t.Error("another nonce's marker counts")
	}
}

func TestResult(t *testing.T) {
	typed := commandLine("echo hi", "abc") + "\r\n"
	for _, tc := range []struct {
		name, out, body string
		rc              int
		done            bool
	}{
		{"only the echo", typed, "", 0, false},
		{"begun", typed + "E2EBabc\r\nhi\r\n", "", 0, false},
		{"done", typed + "E2EBabc\r\nhi\r\nE2EEabc rc=0\r\n/ # ", "hi\n", 0, true},
		{"no newline before the end marker", "E2EBabc\r\nxE2EEabc rc=3\r\n", "x", 3, true},
		{"no output", "E2EBabc\r\nE2EEabc rc=1\r\n", "", 1, true},
		{"status line incomplete", "E2EBabc\r\nE2EEabc rc=1", "", 0, false},
		{"another nonce", "E2EBzzz\r\nE2EEzzz rc=0\r\n", "", 0, false},
		{"the guest's own lines", "E2EBabc\r\na\r\nE2E-DHCP renew 172.18.0.9/16\r\nb\r\nE2EEabc rc=0\r\n", "a\nb\n", 0, true},
	} {
		body, rc, done := result(tc.out, "abc")
		if body != tc.body || rc != tc.rc || done != tc.done {
			t.Errorf("%s: result = %q, %d, %v; want %q, %d, %v", tc.name, body, rc, done, tc.body, tc.rc, tc.done)
		}
	}
}

func TestCheckCommand(t *testing.T) {
	if err := checkCommand("echo 'hi there' | grep -q hi && true"); err != nil {
		t.Errorf("checkCommand of a short command = %v", err)
	}
	if err := checkCommand(strings.Repeat("x", maxLine)); err == nil {
		t.Errorf("checkCommand of a %d-byte command succeeded; the typed line would not fit", maxLine)
	}
	for _, bad := range []string{"echo a\necho b", "echo a\r", "echo\ta", "echo \x03", "echo \x7f"} {
		if err := checkCommand(bad); err == nil {
			t.Errorf("checkCommand(%q) succeeded; a control byte would end or edit the typed line", bad)
		}
	}
}

func TestLastLines(t *testing.T) {
	if got := lastLines("a\nb\nc\nd", 2); got != "c\nd" {
		t.Errorf("lastLines = %q, want %q", got, "c\nd")
	}
	if got := lastLines("a", 5); got != "a" {
		t.Errorf("lastLines of one line = %q", got)
	}
}

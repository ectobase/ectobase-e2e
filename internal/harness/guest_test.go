// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPingCount(t *testing.T) {
	out := "PING 10.20.0.3 (10.20.0.3): 56 data bytes\n64 bytes from 10.20.0.3: seq=0 ttl=64 time=0.5 ms\n\n--- 10.20.0.3 ping statistics ---\n300 packets transmitted, 296 packets received, 1% packet loss\nround-trip min/avg/max = 0.3/0.6/9.1 ms\n"
	if tx, rx, ok := PingCount(out); !ok || tx != 300 || rx != 296 {
		t.Errorf("PingCount = %d, %d, %v; want 300, 296", tx, rx, ok)
	}
	if _, _, ok := PingCount("ping: sendto: Network unreachable\n"); ok {
		t.Error("PingCount without a summary is ok")
	}
}

func TestGuestAddress(t *testing.T) {
	out := "2: eth0    inet 10.20.0.7/24 scope global eth0\\       valid_lft forever preferred_lft forever\n52:54:00:12:34:56\n"
	ip, mac, ok := GuestAddress(out)
	if !ok || ip != "10.20.0.7" || mac != "52:54:00:12:34:56" {
		t.Errorf("GuestAddress = %q, %q, %v", ip, mac, ok)
	}
	if _, _, ok := GuestAddress("52:54:00:12:34:56\n"); ok {
		t.Error("GuestAddress without an inet line is ok")
	}
}

func TestSHA256Of(t *testing.T) {
	h := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if got, ok := SHA256Of(h + "  -\n"); !ok || got != h {
		t.Errorf("SHA256Of = %q, %v", got, ok)
	}
	if _, ok := SHA256Of("dd: /dev/vda: Input/output error\n"); ok {
		t.Error("SHA256Of an error is ok")
	}
}

func TestReadDataScriptFailsWhenDdFails(t *testing.T) {
	script := strings.ReplaceAll(ReadDataScript, "/dev/vda", filepath.Join(t.TempDir(), "missing"))
	out, err := exec.Command("sh", "-c", script).CombinedOutput()
	if err == nil {
		t.Fatalf("the read script succeeded without its disk: %q", out)
	}
	if h, ok := SHA256Of(string(out)); ok {
		t.Errorf("the read script printed a hash without its disk: %s", h)
	}
}

func TestReadDataScriptHashesTheDataArea(t *testing.T) {
	disk := filepath.Join(t.TempDir(), "disk")
	data := make([]byte, 68<<20)
	copy(data[64<<20:], "E2E-DATA")
	if err := os.WriteFile(disk, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// O_DIRECT is not supported on every filesystem the test runs on
	// (tmpfs): drop it for the test.
	script := strings.ReplaceAll(ReadDataScript, "/tmp/", t.TempDir()+"/")
	script = strings.ReplaceAll(strings.ReplaceAll(script, "/dev/vda", disk), " iflag=direct", "")
	out, err := exec.Command("sh", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	sum := sha256.Sum256(data[64<<20:])
	if h, ok := SHA256Of(string(out)); !ok || h != hex.EncodeToString(sum[:]) {
		t.Errorf("hash = %q (%v), want %x", h, ok, sum)
	}
	if len(ReadDataScript)+75 > 900 {
		t.Errorf("ReadDataScript is %d bytes; the console takes at most 825", len(ReadDataScript))
	}
}

// fakeDocker puts a docker on PATH that runs body (sh) and returns its
// call log.
func fakeDocker(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho x >> " + calls + "\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return calls
}

func callCount(t *testing.T, calls string) int {
	t.Helper()
	b, err := os.ReadFile(calls)
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "x")
}

var testGuest = Guest{Node: "w", ID: "i", MachineID: "m", Epoch: 1}

func TestConsoleScriptStatus(t *testing.T) {
	fakeDocker(t, `echo out; exit 3`)
	out, rc, err := (&Env{}).Console(context.Background(), testGuest, "false", 5*time.Second)
	if err != nil || rc != 3 || !strings.Contains(out, "out") {
		t.Errorf("Console = %q, %d, %v; want the script's status 3 and no error", out, rc, err)
	}
}

func TestConsoleDockerExecFailureIsAnError(t *testing.T) {
	for _, c := range []struct {
		rc     int
		stderr string
	}{
		{126, "OCI runtime exec failed: exec failed: unable to start container process"},
		{127, "OCI runtime exec failed: exec: \"/opt/e2e/bin/e2e-console\": no such file"},
		{1, "Error response from daemon: container w is not running"},
	} {
		fakeDocker(t, fmt.Sprintf(`echo %q >&2; exit %d`, c.stderr, c.rc))
		_, rc, err := (&Env{}).Console(context.Background(), testGuest, "true", 5*time.Second)
		if err == nil {
			t.Errorf("exit %d with %q: no error (rc %d)", c.rc, c.stderr, rc)
		}
	}
}

func TestConsoleRetriesOnlyNotTyped(t *testing.T) {
	calls := fakeDocker(t, `echo "e2e-console: rpc error: code = Unavailable" >&2; exit 254`)
	_, rc, err := (&Env{}).Console(context.Background(), testGuest, "true", 2500*time.Millisecond)
	if err == nil || rc != ConsoleNotTyped {
		t.Errorf("Console = %d, %v; want 254 and an error", rc, err)
	}
	if n := callCount(t, calls); n < 2 {
		t.Errorf("ran e2e-console %d times after 254s; want a retry", n)
	}
	calls = fakeDocker(t, `echo "e2e-console: waiting for the shell: deadline" >&2; exit 255`)
	if _, rc, err := (&Env{}).Console(context.Background(), testGuest, "true", 2500*time.Millisecond); err == nil || rc != ConsoleFailed {
		t.Errorf("Console = %d, %v; want 255 and an error", rc, err)
	}
	if n := callCount(t, calls); n != 1 {
		t.Errorf("ran e2e-console %d times after a 255; want 1", n)
	}
}

func TestConsoleInterruptedIsAnError(t *testing.T) {
	fakeDocker(t, `trap 'exit 130' INT; while :; do sleep 0.1; done`)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, rc, err := (&Env{}).Console(ctx, testGuest, "sleep 100", 5*time.Second)
	if err == nil {
		t.Fatalf("an interrupted console returned rc %d and no error", rc)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error %v does not carry the context's end", err)
	}
}

func TestLongestGap(t *testing.T) {
	line := func(seq int) string {
		return fmt.Sprintf("64 bytes from 10.20.0.3: seq=%d ttl=64 time=0.5 ms\n", seq)
	}
	out := "PING 10.20.0.3 (10.20.0.3): 56 data bytes\n" + line(0) + line(1) + line(5) + line(6) + line(6) + " DUP!\n" + line(9)
	for _, tc := range []struct {
		name string
		out  string
		tx   int
		want int
	}{
		{"seq 2-4 missing", out, 10, 3},
		{"the tail missing", out, 14, 4},
		{"none answered", "", 4, 4},
		{"none sent", out, 0, 0},
		{"a seq past tx is ignored", line(7), 3, 3},
	} {
		if got := LongestGap(tc.out, tc.tx); got != tc.want {
			t.Errorf("%s: LongestGap = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestPingGaps(t *testing.T) {
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("no awk")
	}
	var b strings.Builder
	b.WriteString("PING 10.20.0.3 (10.20.0.3): 56 data bytes\n")
	for seq := range 60 {
		rtt := 0.5
		switch {
		case seq >= 10 && seq < 15:
			continue // lost
		case seq >= 15 && seq < 40:
			rtt = float64(40-seq) * 100 // held until 4.0 s
		}
		fmt.Fprintf(&b, "64 bytes from 10.20.0.3: seq=%d ttl=64 time=%.3f ms\n", seq, rtt)
	}
	file := filepath.Join(t.TempDir(), "ping")
	if err := os.WriteFile(file, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sh", "-c", PingGapsScript(file, 0.1)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	lost, silence, slowest, ok := ParsePingGaps(string(out))
	if !ok || lost != 5 || silence != 3.1 || slowest != 2500 {
		t.Errorf("%q: lost %d, silence %v s, slowest %v ms (%v); want 5, 3.1, 2500", out, lost, silence, slowest, ok)
	}
}

func TestNewestRun(t *testing.T) {
	run := func(role string, epoch int64, host string) (x Instance) {
		x.Metadata = Meta{Name: fmt.Sprintf("web.e%d", epoch), UID: "u", Labels: map[string]string{labelMachineUID: "m"}}
		x.Spec.Role, x.Spec.Epoch, x.Status.Host = role, epoch, host
		return x
	}
	items := []Instance{run("Assignment", 9, ""), run("Execution", 3, "h2"), run("Execution", 2, "h1"), run("Execution", 4, ""), run("MigrationTarget", 5, "h1")}
	if g := newestRun(CellA, items, 0); g.Epoch != 3 || g.Node != "h2" || g.Run != "web.e3" || g.MachineID != "m" || g.Cell != CellA {
		t.Errorf("the newest run is %+v, want web.e3 on h2", g)
	}
	if g := newestRun(CellA, items, 2); g.Epoch != 2 || g.Node != "h1" {
		t.Errorf("the run of epoch 2 is %+v", g)
	}
	if g := newestRun(CellA, items, 7); g.Epoch != 0 {
		t.Errorf("there is no run of epoch 7: %+v", g)
	}
}

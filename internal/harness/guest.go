// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Guest is a VM as its host's console reaches it: the host and the ERI MachineRef that
// core's computelet uses for the run of the Machine.
type Guest struct {
	// Node is the host (kind worker) that it runs on.
	Node string
	// Cell is the host's cell. The run is its object, not central's.
	Cell *Cell
	// Run is the run's name in the cell, "<machine>.e<epoch>", which its grants' names
	// and that of a Fence of it (Fence) start with, and ID its UID.
	Run, ID string
	// MachineID is the Machine's UID.
	MachineID string
	// Epoch is the run's epoch, the Machine's status.executionEpoch.
	Epoch int64
}

// Fence is the name of the cell's Fence of g's run, if it makes one.
func (g Guest) Fence() string { return FenceName(g.Run, g.MachineID) }

// Machine reads Machine ns/name in central.
func (e *Env) Machine(ctx context.Context, ns, name string) (Machine, error) {
	var m Machine
	err := e.Get(ctx, &m, "-n", ns, ResMachine, name)
	return m, err
}

// GuestOf is the current run of Machine ns/name (RunOf).
func (e *Env) GuestOf(ctx context.Context, ns, name string) (Guest, error) {
	m, err := e.Machine(ctx, ns, name)
	if err != nil {
		return Guest{}, err
	}
	return e.RunOf(ctx, m)
}

// RunOf is the current run of Machine m, by the word of its host's cell. It asks central
// nothing, so with an m read before it works while central is away. Central has one
// MachineInstance of m, the assignment. The cell has a copy of that, which names the
// epoch that the cell runs, and the instance of that epoch.
func (e *Env) RunOf(ctx context.Context, m Machine) (Guest, error) {
	if m.Status.Epoch == 0 || m.Status.Host == "" {
		return Guest{}, fmt.Errorf("machine %s/%s is not placed yet (epoch %d, host %q)", m.Metadata.Namespace, m.Metadata.Name, m.Status.Epoch, m.Status.Host)
	}
	c := CellOf(m.Status.Host)
	if c == nil {
		return Guest{}, fmt.Errorf("%q is no cell's host", m.Status.Host)
	}
	a, err := e.instanceIn(ctx, c, m, m.Status.Epoch)
	if err != nil {
		return Guest{}, err
	}
	if a.Status.Execution == nil || a.Status.Execution.Epoch == 0 {
		return Guest{}, fmt.Errorf("%s runs nothing of %s yet", c.Name, a.Metadata.Name)
	}
	x, err := e.instanceIn(ctx, c, m, a.Status.Execution.Epoch)
	if err != nil {
		return Guest{}, err
	}
	if x.Spec.AssignmentRef == nil || x.Status.Host == "" {
		return Guest{}, fmt.Errorf("%s in %s is no run with a host: role %s, host %q", x.Metadata.Name, c.Name, x.Spec.Role, x.Status.Host)
	}
	return Guest{Node: x.Status.Host, Cell: c, Run: x.Metadata.Name, ID: x.Metadata.UID, MachineID: m.Metadata.UID, Epoch: x.Spec.Epoch}, nil
}

// FindRun is the run of the Machine ns/name by the word of the cells alone, so it needs no
// central. epoch chooses the run; with 0 it is the newest one, for a run that was cut off
// may still be on record at its host. A run without a host is none yet.
func (e *Env) FindRun(ctx context.Context, ns, name string, epoch int64) (Guest, error) {
	var found Guest
	for _, c := range Cells {
		var l List[Instance]
		if err := e.CellGet(ctx, c, &l, "-n", ns, ResMachineInstance, "-l", labelMachine+"="+name); err != nil {
			return Guest{}, err
		}
		if g := newestRun(c, l.Items, epoch); g.Epoch > found.Epoch {
			found = g
		}
	}
	if found.Epoch == 0 {
		return Guest{}, fmt.Errorf("no cell runs %s/%s now", ns, name)
	}
	return found, nil
}

// The labels of a MachineInstance that name its Machine.
const (
	labelMachine    = "runtime.ectobase.dev/machine"
	labelMachineUID = "runtime.ectobase.dev/machine-uid"
)

// newestRun is the run of the highest epoch among items of cell c, or that of epoch if it is
// not 0. The zero Guest is none.
func newestRun(c *Cell, items []Instance, epoch int64) (g Guest) {
	for _, x := range items {
		if x.Spec.Role != "Execution" || x.Status.Host == "" || x.Spec.Epoch <= g.Epoch || epoch != 0 && x.Spec.Epoch != epoch {
			continue
		}
		g = Guest{Node: x.Status.Host, Cell: c, Run: x.Metadata.Name, ID: x.Metadata.UID, MachineID: x.Metadata.Labels[labelMachineUID], Epoch: x.Spec.Epoch}
	}
	return g
}

// instanceIn is m's MachineInstance of epoch in cell c.
func (e *Env) instanceIn(ctx context.Context, c *Cell, m Machine, epoch int64) (i Instance, err error) {
	err = e.CellGet(ctx, c, &i, "-n", m.Metadata.Namespace, ResMachineInstance, fmt.Sprintf("%s.e%d", m.Metadata.Name, epoch))
	return i, err
}

// e2e-console's statuses of a failure of the console itself (Task 5,
// review fixes): ConsoleNotTyped, nothing was typed, so running it again
// is safe; ConsoleFailed, the script may have run.
const (
	ConsoleNotTyped = 254
	ConsoleFailed   = 255
)

// consoleRetry is the pause before Console runs e2e-console again after a
// ConsoleNotTyped.
const consoleRetry = time.Second

// Console runs script on g's serial console (e2e-console on g's host,
// through the MachineRuntime's Exec) and returns its output and exit
// status. err is set only when the console itself failed: e2e-console's
// 254 or 255, or docker exec's own failure. It runs e2e-console again,
// every consoleRetry within timeout, only after a 254 (the runtime was
// unreachable, refused the start, or another session held the console
// the whole time): never after a 255, because the script may have run,
// and a script such as WriteDataScript must not run twice. A script's
// own status 254 or 255 reads as a console failure. A non-zero status
// with standard error that is not e2e-console's own (docker exec's
// "OCI runtime exec failed" 126/127, "Error response from daemon"), or
// any failure after ctx ended (an interrupted docker exec exits 130), is
// an error too, never the script's status. Lines starting with "E2E-"
// (the guest init's) are not in the output: e2e-console leaves them out.
func (e *Env) Console(ctx context.Context, g Guest, script string, timeout time.Duration) (string, int, error) {
	deadline := time.Now().Add(timeout)
	for {
		left := max(time.Until(deadline), time.Second)
		cctx, cancel := context.WithTimeout(ctx, left+30*time.Second)
		out, err := Run(cctx, "docker", "exec", g.Node, ConsolePath, "--endpoint", MachineEndpoint,
			"--id", g.ID, "--machine-id", g.MachineID, "--epoch", strconv.FormatInt(g.Epoch, 10),
			"--timeout", left.String(), "--", script)
		cancel()
		if err == nil {
			return out, 0, nil
		}
		rc := ExitCode(err)
		if ctx.Err() != nil {
			return out, rc, fmt.Errorf("%w (%w)", err, ctx.Err())
		}
		if rc == ConsoleNotTyped && time.Until(deadline) > consoleRetry {
			time.Sleep(consoleRetry)
			continue
		}
		if rc <= 0 || rc >= ConsoleNotTyped || !consoleStderr(Stderr(err)) {
			return out, rc, err
		}
		return out, rc, nil
	}
}

// consoleStderr reports whether stderr is empty or only e2e-console's own
// lines: a status that comes with anything else is docker exec's.
func consoleStderr(stderr string) bool {
	for l := range strings.Lines(stderr) {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "e2e-console:") {
			return false
		}
	}
	return true
}

// The guest's data area: 4 MiB at 64 MiB of the boot disk, past the ESP
// and inside the 128 MiB image, written and read with O_DIRECT. Each
// script hashes a file only after its dd succeeded, so a failed read or
// write is a non-zero status, never the hash of nothing.
const (
	WriteDataScript = `dd if=/dev/urandom of=/tmp/e2e.blk bs=1M count=4 2>/dev/null && dd if=/tmp/e2e.blk of=/dev/vda bs=1M seek=64 count=4 oflag=direct conv=notrunc 2>/dev/null && sha256sum /tmp/e2e.blk`
	ReadDataScript  = `dd if=/dev/vda of=/tmp/e2e.rd bs=1M skip=64 count=4 iflag=direct 2>/dev/null && sha256sum /tmp/e2e.rd`
)

var (
	pingSummary = regexp.MustCompile(`(\d+) packets transmitted, (\d+) packets received`)
	inetRE      = regexp.MustCompile(`inet (\d+\.\d+\.\d+\.\d+)/\d+`)
	macRE       = regexp.MustCompile(`(?m)^((?:[0-9a-f]{2}:){5}[0-9a-f]{2})$`)
	pingSeq     = regexp.MustCompile(`seq=(\d+)\b`)
)

// PingCount reads busybox ping's summary: packets sent and answered.
func PingCount(out string) (tx, rx int, ok bool) {
	all := pingSummary.FindAllStringSubmatch(out, -1)
	if len(all) == 0 {
		return 0, 0, false
	}
	m := all[len(all)-1]
	tx, _ = strconv.Atoi(m[1])
	rx, _ = strconv.Atoi(m[2])
	return tx, rx, true
}

// GuestAddress reads `ip -4 -o addr show dev eth0; cat
// /sys/class/net/eth0/address`: the DHCP address and the MAC.
func GuestAddress(out string) (ip, mac string, ok bool) {
	m := inetRE.FindStringSubmatch(out)
	mm := macRE.FindStringSubmatch(normalizeNewlines(out))
	if m == nil || mm == nil {
		return "", "", false
	}
	return m[1], mm[1], true
}

// SHA256Of reads sha256sum's hash.
func SHA256Of(out string) (string, bool) {
	f := strings.Fields(out)
	if len(f) == 0 || len(f[0]) != 64 || strings.Trim(f[0], "0123456789abcdef") != "" {
		return "", false
	}
	return f[0], true
}

func normalizeNewlines(s string) string { return strings.ReplaceAll(s, "\r", "") }

// LongestGap is the longest run of unanswered pings in busybox ping's
// per-packet output (ping without -q) of tx pings, sequence numbers 0 to
// tx-1. With one ping a second it is the longest interruption in seconds.
func LongestGap(out string, tx int) int {
	answered := make([]bool, tx)
	for _, m := range pingSeq.FindAllStringSubmatch(out, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n < tx {
			answered[n] = true
		}
	}
	longest, run := 0, 0
	for _, ok := range answered {
		if ok {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return longest
}

// PingGapsScript prints, for a busybox ping's output in file, sent every
// interval seconds: "longest-lost N silence S slowest-ms R". N is the longest
// run of unanswered requests; S the longest time without any answer, by when
// each arrived (when it was sent, by its sequence number, plus its time). A
// host that holds packets for a paused guest answers them late: S counts that
// pause, N does not.
func PingGapsScript(file string, interval float64) string {
	return fmt.Sprintf(`awk -v i=%g '/ seq=/{s=$0;sub(/.* seq=/,"",s);s+=0;r=$0;sub(/.* time=/,"",r);r+=0;`+
		`a=s*i+r/1000;if(!n++){p=-1;l=0} if(s-p-1>g)g=s-p-1; if(s>p)p=s; if(a-l>q)q=a-l; if(a>l)l=a; if(r>w)w=r}`+
		` END{printf "longest-lost %%d silence %%.2f slowest-ms %%.1f\n",g,q,w}' %s`, interval, file)
}

var pingGaps = regexp.MustCompile(`longest-lost (\d+) silence ([\d.]+) slowest-ms ([\d.]+)`)

// ParsePingGaps reads PingGapsScript's line.
func ParsePingGaps(out string) (lost int, silence, slowestMS float64, ok bool) {
	m := pingGaps.FindStringSubmatch(out)
	if m == nil {
		return 0, 0, 0, false
	}
	lost, _ = strconv.Atoi(m[1])
	silence, _ = strconv.ParseFloat(m[2], 64)
	slowestMS, _ = strconv.ParseFloat(m[3], 64)
	return lost, silence, slowestMS, true
}

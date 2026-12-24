// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Command e2e-guest runs in the suite's guest (nix/guest.nix puts it there)
// for the live migration benchmark. The suite drives it over the serial
// console:
//
//	e2e-guest load RUN LOAD DEVICE...  start the ticker, the echo server and a writer per disk
//	e2e-guest probe ADDRESS            start probing the echo server at ADDRESS
//	e2e-guest stop                     stop what was started and print its report as JSON
//
// Each part is a process of its own, so that the writers do not delay the
// ticker inside one Go runtime.
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/guestload"
)

const (
	dir = "/tmp/e2e-guest"
	// tick is how long the ticker sleeps: the resolution of the pause it sees.
	tick = time.Millisecond
	// probeEvery is the time between two probes: the resolution of the
	// outage the peer sees.
	probeEvery = 5 * time.Millisecond
	echoPort   = ":7777"
	// stopWait bounds the wait for the parts' reports.
	stopWait = 60 * time.Second
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Println("e2e-guest:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("load, probe or stop?")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	switch cmd, args := args[0], args[1:]; {
	case cmd == "load" && len(args) >= 3:
		if _, ok := guestload.Loads[args[1]]; !ok {
			return fmt.Errorf("no load %q", args[1])
		}
		parts := [][]string{{"tick"}, {"echo"}}
		for _, dev := range args[2:] {
			parts = append(parts, []string{"write", args[0], args[1], dev})
		}
		return start(parts...)
	case cmd == "probe" && len(args) == 1:
		return start([]string{"send", args[0]})
	case cmd == "stop":
		return stopAll()
	case cmd == "tick":
		return part("tick", func() (any, error) { return ticks(ctx), nil })
	case cmd == "echo":
		return part("echo", func() (any, error) { return struct{}{}, echo(ctx) })
	case cmd == "write" && len(args) == 3:
		run, err := strconv.ParseUint(args[0], 16, 64)
		if err != nil {
			return err
		}
		return part("write-"+filepath.Base(args[2]), func() (any, error) { return write(ctx, run, guestload.Loads[args[1]], args[2]) })
	case cmd == "send" && len(args) == 1:
		return part("send", func() (any, error) { return probe(ctx, args[0]) })
	default:
		return fmt.Errorf("unknown command %q", os.Args[1:])
	}
}

// start runs each of parts as a process of its own.
func start(parts ...[]string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for i, args := range parts {
		c := exec.Command("/proc/self/exe", args...)
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := c.Start(); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.pid", i)), []byte(strconv.Itoa(c.Process.Pid)), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// result is what a part leaves in dir when it ends.
type result struct {
	Part   string
	Error  string
	Report json.RawMessage
}

// part runs f and leaves its result.
func part(name string, f func() (any, error)) error {
	report, err := f()
	r := result{Part: name}
	if err != nil {
		r.Error = err.Error()
	}
	if r.Report, err = json.Marshal(report); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name+".json"))
}

// stopAll ends the parts, waits for their results and prints the report: a
// LoadReport, or a ProbeReport.
func stopAll() error {
	pids, _ := filepath.Glob(filepath.Join(dir, "*.pid"))
	if len(pids) == 0 {
		return errors.New("nothing was started")
	}
	for _, f := range pids {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		pid, err := strconv.Atoi(string(b))
		if err != nil {
			return err
		}
		_ = syscall.Kill(pid, syscall.SIGTERM) // one that ended left its result
	}
	var files []string
	for deadline := time.Now().Add(stopWait); ; time.Sleep(10 * time.Millisecond) {
		if files, _ = filepath.Glob(filepath.Join(dir, "*.json")); len(files) == len(pids) {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%d of %d parts ended: %v", len(files), len(pids), files)
		}
	}
	var load guestload.LoadReport
	var sent *guestload.ProbeReport
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var r result
		if err := json.Unmarshal(b, &r); err != nil {
			return err
		}
		var into any = &struct{}{}
		var w guestload.WriteReport
		switch {
		case r.Part == "tick":
			into = &load.Ticks
		case r.Part == "send":
			sent = &guestload.ProbeReport{}
			into = sent
		case strings.HasPrefix(r.Part, "write-"):
			into = &w
		}
		if err := json.Unmarshal(r.Report, into); err != nil {
			return err
		}
		if w.Device != "" {
			load.Writes = append(load.Writes, w)
		} else if r.Error != "" {
			return fmt.Errorf("%s: %s", r.Part, r.Error)
		}
	}
	var out any = load
	if sent != nil {
		out = sent
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}

// ticks counts in memory, with no disk or network involved: its longest gap
// is how long the guest did not run.
func ticks(ctx context.Context) guestload.Gaps {
	var g guestload.Gaps
	for t0 := time.Now(); ctx.Err() == nil; time.Sleep(tick) {
		g.Add(time.Since(t0))
	}
	return g
}

// write writes the records of run to dev, one after another from
// guestload.Offset, until ctx ends or a write fails. It returns once the
// disk answered every write it issued.
func write(ctx context.Context, run uint64, load guestload.Load, dev string) (guestload.WriteReport, error) {
	rep := guestload.WriteReport{Device: dev}
	f, err := os.OpenFile(dev, os.O_WRONLY|syscall.O_DIRECT, 0)
	if err != nil {
		rep.Error = err.Error()
		return rep, err
	}
	defer func() { _ = f.Close() }()
	size, err := f.Seek(0, 2)
	if err != nil {
		rep.Error = err.Error()
		return rep, err
	}
	room := uint64(size-guestload.Offset)/guestload.BlockSize - 1 // the block after the last stays another run's
	// Every write blocks a thread; each gets a P, so that none waits for
	// the runtime to notice.
	runtime.GOMAXPROCS(load.Depth + 1)
	var (
		next   atomic.Uint64
		failed atomic.Bool
		mu     sync.Mutex
		wg     sync.WaitGroup
	)
	t0 := time.Now()
	for range load.Depth {
		// O_DIRECT needs aligned memory.
		buf, err := syscall.Mmap(-1, 0, guestload.BlockSize, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
		if err != nil {
			rep.Error = err.Error()
			return rep, err
		}
		wg.Go(func() {
			for due := time.Now(); ctx.Err() == nil && !failed.Load(); {
				seq := next.Add(1) - 1
				if seq >= room {
					failed.Store(true)
					mu.Lock()
					rep.Full = true
					mu.Unlock()
					return
				}
				issued := time.Now()
				guestload.Fill(buf, run, seq, issued.UnixNano())
				_, err := f.WriteAt(buf, guestload.Offset+int64(seq)*guestload.BlockSize)
				took := time.Since(issued)
				mu.Lock()
				if err != nil {
					failed.Store(true)
					if rep.Error == "" {
						rep.Error = fmt.Sprintf("record %d: %v", seq, err)
					}
				} else {
					rep.Acked++
					rep.Acks.Add(time.Since(t0))
					rep.SlowestMS = max(rep.SlowestMS, float64(took.Microseconds())/1000)
				}
				mu.Unlock()
				if load.Every > 0 {
					if due = due.Add(load.Every); time.Until(due) < 0 {
						due = time.Now()
					}
					time.Sleep(time.Until(due))
				}
			}
		})
	}
	wg.Wait()
	return rep, nil
}

// echo answers every datagram with itself.
func echo(ctx context.Context) error {
	c, err := net.ListenPacket("udp4", echoPort)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	b := make([]byte, 64)
	for {
		n, from, err := c.ReadFrom(b)
		if ctx.Err() != nil {
			return nil
		}
		if err == nil {
			_, _ = c.WriteTo(b[:n], from)
		}
	}
}

// probe sends a numbered datagram to the echo server at ip every probeEvery
// and records when the answers arrive, until ctx ends.
func probe(ctx context.Context, ip string) (guestload.ProbeReport, error) {
	var rep guestload.ProbeReport
	c, err := net.Dial("udp4", ip+echoPort)
	if err != nil {
		return rep, err
	}
	t0 := time.Now()
	var wg sync.WaitGroup
	var answered []bool
	wg.Go(func() {
		b := make([]byte, 64)
		for {
			n, err := c.Read(b)
			now := time.Since(t0)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil || n != 16 { // a refused port: no server yet
				continue
			}
			seq := int(binary.LittleEndian.Uint64(b))
			for len(answered) <= seq {
				answered = append(answered, false)
			}
			if answered[seq] {
				continue
			}
			answered[seq] = true
			rep.Received++
			rep.Replies.Add(now)
			sent := time.Duration(binary.LittleEndian.Uint64(b[8:]))
			rep.SlowestRTTMS = max(rep.SlowestRTTMS, float64((now-sent).Microseconds())/1000)
		}
	})
	t := time.NewTicker(probeEvery)
	defer t.Stop()
	for b := make([]byte, 16); ctx.Err() == nil; <-t.C {
		binary.LittleEndian.PutUint64(b, uint64(rep.Sent))
		binary.LittleEndian.PutUint64(b[8:], uint64(time.Since(t0)))
		_, _ = c.Write(b) // one that cannot be sent counts as lost
		rep.Sent++
	}
	time.Sleep(200 * time.Millisecond) // the last answers
	_ = c.Close()
	wg.Wait()
	run := 0
	for _, ok := range answered {
		if run++; ok {
			run = 0
		}
		rep.LongestLost = max(rep.LongestLost, run)
	}
	return rep, nil
}

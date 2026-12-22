// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVMMOfInstance(t *testing.T) {
	proc := t.TempDir()
	write := func(path, content string) {
		p := filepath.Join(proc, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for pid, id := range map[string]string{"10": "aaa", "11": "bbb"} {
		write(pid+"/comm", "cloud-hyperviso\n")
		write(pid+"/cgroup", "0::/system.slice/docker-1.scope/ectobase.slice/ectobase-vm-"+id+".service\n")
	}
	write("12/comm", "ectobase-ch-rel\n")
	write("12/cgroup", "0::/ectobase-vm-ccc.service\n")
	write("11/task/11/comm", "cloud-hyperviso\n")
	write("11/task/11/schedstat", "999 0 1\n")
	write("11/task/13/comm", "vcpu0\n")
	write("11/task/13/schedstat", "100 5 1\n")
	write("11/task/14/comm", "vcpu1\n")
	write("11/task/14/schedstat", "20 5 1\n")
	if pid := FindVMM(proc, "bbb"); pid != 11 {
		t.Errorf("bbb's VMM is %d, want 11", pid)
	}
	for _, id := range []string{"ccc", "aa", "ddd"} {
		if pid := FindVMM(proc, id); pid != 0 {
			t.Errorf("%s's VMM is %d, want none", id, pid)
		}
	}
	if ns, n := VCPUTime(proc, 11); ns != 120 || n != 2 {
		t.Errorf("VCPUTime = %d of %d threads, want 120 of 2", ns, n)
	}
	if ns, n := VCPUTime(proc, 99); ns != 0 || n != 0 {
		t.Errorf("a gone VMM's VCPUTime = %d of %d threads", ns, n)
	}
}

func TestExecuting(t *testing.T) {
	origin := time.Now()
	at := func(ms int) time.Time { return origin.Add(time.Duration(ms) * time.Millisecond) }
	var s []VCPUSample
	ns := int64(0)
	for ms := 0; ms <= 1500; ms += 10 {
		switch {
		case ms > 200 && ms <= 600, ms > 1000:
			ns += int64(200 * time.Microsecond) // runs: 2 ms in 100 ms
		case ms == 50:
			ns += int64(100 * time.Microsecond) // the threads' start
		}
		s = append(s, VCPUSample{At: at(ms), NS: ns})
	}
	got := Executing(s, origin)
	if len(got) != 2 || !got[0].First.Equal(at(210)) || !got[1].First.Equal(at(1010)) || !got[1].Last.Equal(at(1500)) {
		t.Fatalf("Executing = %+v, want about 210–600 and 1010–1500 ms", got)
	}
	if d := got[0].Last.Sub(origin); d < 590*time.Millisecond || d > 600*time.Millisecond {
		t.Errorf("the first span ends at %v, want about 600ms", d)
	}
}

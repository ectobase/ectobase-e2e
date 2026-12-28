// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const (
	// runtimePods selects the pods of the machine runtime.
	runtimePods = "app.kubernetes.io/component=machineruntime"
	// machineDevices is how many volumes and interfaces a Machine has at most
	// (core's MaxMachineDevices).
	machineDevices = 28
	// killTries is how often testKilledWhilePlugging adds the disk until it hits the moment.
	// The kubelet waits longer after each kill.
	killTries = 4
)

// setDisks gives the Machine name its boot disk and vols, and no other.
func setDisks(t *testing.T, name string, vols ...string) {
	t.Helper()
	patch(t, name, map[string]any{"spec": map[string]any{"volumes": disksPatch(name, vols...)}})
}

// disksPatch is spec.volumes with the boot disk of the Machine name and vols.
func disksPatch(name string, vols ...string) []map[string]any {
	out := []map[string]any{{"name": "root", "volumeRef": map[string]any{"name": name + "-root"}}}
	for _, v := range vols {
		out = append(out, map[string]any{"name": v, "volumeRef": map[string]any{"name": v}})
	}
	return out
}

// waitDisks waits until the Machine name says that its VM has want disks, and waits for none.
func waitDisks(t *testing.T, name string, timeout time.Duration, want int) {
	t.Helper()
	waitMachine(t, name, timeout, fmt.Sprintf("%s to say that it has %d disks", name, want), func(m harness.Machine) (bool, error) {
		ok := len(m.Status.Volumes) == want
		for _, v := range m.Status.Volumes {
			ok = ok && v.Attached && v.Message == ""
		}
		return ok, nil
	})
}

// sameRun fails unless the guest g of the Machine before still runs: no boot, no new epoch, no Fence.
func sameRun(t *testing.T, g harness.Guest, before harness.Machine, boot string, start fenced, when string) {
	t.Helper()
	if now := machine(t, before.Metadata.Name).Status; now.Epoch != before.Status.Epoch || now.ExecutionEpoch != before.Status.ExecutionEpoch {
		t.Fatalf("%s: %s went from epoch %d, running at %d, to %d and %d", when, before.Metadata.Name, before.Status.Epoch, before.Status.ExecutionEpoch, now.Epoch, now.ExecutionEpoch)
	}
	if id := bootID(t, g); id != boot {
		t.Fatalf("%s: the boot id of %s went from %s to %s: it rebooted", when, before.Metadata.Name, boot, id)
	}
	nothingFenced(t, start, before.Metadata.Name, when)
}

// killWhilePlugging waits on the host for the moment in which the machine runtime has it on
// record that it plugs a disk into the VM $0, and not yet that it is in. It then stops the
// VMM, kills the runtime and lets the VMM go on. It prints HIT if the record still said so with
// both of them stopped: the runtime died before it had the answer to vm.add-disk on record.
// It prints MISSED if the runtime was faster, and then the disk is in as usual.
const killWhilePlugging = `
state=/var/lib/ectobase-ch/vm/$0/state.json
vmm=$(systemctl show -p MainPID --value "ectobase-vm-$0.service")
[ "$vmm" -gt 1 ]
grep -q cloud-hyperviso "/proc/$vmm/comm"
runtime=
for p in /proc/[0-9]*; do
  exe=$(readlink "$p/exe" || true)
  case "$exe" in */ectobase-ch-machineruntime) runtime="$runtime ${p#/proc/}" ;; esac
done
[ -n "$runtime" ]
trap 'kill -CONT "$vmm"' EXIT
echo READY
end=$((SECONDS + 120))
while [ $SECONDS -lt $end ]; do
  IFS= read -r -d '' s <"$state" || true
  case "$s" in *'"attaching"'*)
    kill -STOP "$vmm"
    kill -KILL $runtime
    sleep 1
    if grep -q '"attaching"' "$state"; then echo HIT; else echo MISSED; fi
    exit 0 ;;
  esac
done
echo "no disk was plugged within two minutes" >&2
exit 1`

// testKilledWhilePlugging: the machine runtime is killed while it plugs a disk into vm-l. Another
// one starts, finds out from the VMM whether the disk is in, and the guest has it once. The
// guest runs on: no boot, no new run, no Fence.
func testKilledWhilePlugging(t *testing.T) {
	m := machine(t, vmL)
	g, start := guest(t, vmL), fencedNow(t)
	boot, before := bootID(t, g), len(disks(t, g))
	vol := vmL + "-killed"
	apply(t, dataVolumeYAML(vol))
	waitVolume(t, vol)

	hit, tries := false, 0
	for tries < killTries && !hit {
		tries++
		type result struct {
			out string
			err error
		}
		done := make(chan result, 1)
		go func() {
			out, err := harness.Run(ctx, "docker", "exec", g.Node, "bash", "-ec", killWhilePlugging, g.ID)
			done <- result{out, err}
		}()
		time.Sleep(3 * time.Second) // it looks at the record by then
		setDisks(t, vmL, vol)
		r := <-done
		if r.err != nil {
			t.Fatalf("killing the machine runtime on %s: %v\n%s", g.Node, r.err, r.out)
		}
		hit = strings.Contains(r.out, "HIT")
		t.Logf("try %d: %s", tries, strings.Join(strings.Fields(r.out), " "))

		dev := diskOf(t, g, vol) // it fails if the guest has two of them
		waitDisks(t, vmL, 5*time.Minute, 2)
		if got := len(disks(t, g)); got != before+1 {
			t.Fatalf("%s has %d disks, want %d", vmL, got, before+1)
		}
		writeReadDevice(t, g, dev)
		sameRun(t, g, m, boot, start, "after the machine runtime was killed")
		if err := waitPodReady(runtimePods, g.Node, 5*time.Minute); err != nil {
			t.Fatalf("the machine runtime of %s after it was killed: %v", g.Node, err)
		}

		setDisks(t, vmL)
		grantGone(t, vol)
		waitDisks(t, vmL, 2*time.Minute, 1)
		if got := len(disks(t, g)); got != before {
			t.Fatalf("%s has %d disks without %s, want %d", vmL, got, vol, before)
		}
	}
	if !hit {
		t.Errorf("the machine runtime was never killed before it had the disk on record, in %d tries: the test shows nothing", tries)
	}
	deleteVolume(t, vol)
	record(t, "live-disk-killed.json", map[string]any{"tries": tries, "hit": hit})
}

// The guest hears of a disk that is to leave by the ACPI event device. Without its driver it runs
// on, and lets no disk go.
const (
	deafGuest    = `cd /sys/bus/platform/drivers/acpi-ged && d=$(ls | grep ACPI0013) && echo "$d" >unbind && echo "$d"`
	hearingGuest = `echo %s >/sys/bus/platform/drivers/acpi-ged/bind`
)

// testGuestKeepsDisk: a disk is taken from vm-l, whose guest does not let go of it. The VM runs
// on and writes to it, its Machine says what it waits for, and the disk stays in use. Once the
// guest listens, the disk leaves by itself, with no new run.
func testGuestKeepsDisk(t *testing.T) {
	m := machine(t, vmL)
	g, start := guest(t, vmL), fencedNow(t)
	boot := bootID(t, g)
	vol := vmL + "-kept"
	apply(t, dataVolumeYAML(vol))
	waitVolume(t, vol)
	setDisks(t, vmL, vol)
	dev := diskOf(t, g, vol)
	waitDisks(t, vmL, 2*time.Minute, 2)

	device := strings.TrimSpace(run(t, g, deafGuest, time.Minute))
	setDisks(t, vmL)
	waitMachine(t, vmL, 2*time.Minute, "the Machine to say that a disk waits for the guest", func(m harness.Machine) (bool, error) {
		for _, v := range m.Status.Volumes {
			if v.Name == vol {
				return v.Attached && strings.Contains(v.Message, "waits for the guest"), nil
			}
		}
		return false, nil
	})
	// Longer than the ten seconds after which a leaving disk rules a live move out.
	time.Sleep(20 * time.Second)
	writeReadDevice(t, g, dev)
	if onlyMapping(t, volumeUID(t, vol)).ReadOnly {
		t.Error("the disk that the guest keeps is mapped read-only")
	}
	sameRun(t, g, m, boot, start, "while the guest keeps the disk")
	if ok, _ := running(g.Node)(machine(t, vmL)); !ok {
		t.Errorf("while the guest keeps the disk: %s", statusOf(machine(t, vmL)))
	}

	run(t, g, fmt.Sprintf(hearingGuest, device), time.Minute)
	grantGone(t, vol)
	waitDisks(t, vmL, 2*time.Minute, 1)
	sameRun(t, g, m, boot, start, "after the guest let go")
	deleteVolume(t, vol)
}

// testAsManyDisks: vm-l gets as many disks as a Machine may have, all at once and while it
// runs. The API refuses one more. It gives them all back, and is the same guest.
func testAsManyDisks(t *testing.T) {
	m := machine(t, vmL)
	g, start := guest(t, vmL), fencedNow(t)
	boot, before := bootID(t, g), len(disks(t, g))
	var vols []string
	manifest := ""
	for i := range machineDevices - 2 { // its interface and its boot disk
		vols = append(vols, fmt.Sprintf("%s-many-%02d", vmL, i))
		manifest += "---\n" + dataVolumeYAML(vols[i])
	}
	apply(t, manifest)
	for _, v := range vols {
		waitVolume(t, v)
	}
	since := time.Now()
	setDisks(t, vmL, vols...)
	waitDisks(t, vmL, 10*time.Minute, 1+len(vols))
	arrived := time.Since(since)
	if got := len(disks(t, g)); got != before+len(vols) {
		t.Fatalf("%s has %d disks, want %d", vmL, got, before+len(vols))
	}
	writeReadDevice(t, g, diskOf(t, g, vols[len(vols)-1]))

	body := fmt.Sprintf(`[{"op":"add","path":"/spec/volumes/-","value":{"name":"more","volumeRef":{"name":%q}}}]`, vols[0]+"-more")
	if out, err := env.Kubectl(ctx, "-n", ns, "patch", harness.ResMachine, vmL, "--type=json", "-p", body); err == nil {
		t.Errorf("a Machine took more than %d volumes and interfaces: %s", machineDevices, out)
	} else if !strings.Contains(err.Error()+out, fmt.Sprint(machineDevices)) {
		t.Errorf("one disk more is refused, and the answer does not name the limit of %d: %v", machineDevices, err)
	}

	since = time.Now()
	setDisks(t, vmL)
	for _, v := range vols {
		grantGone(t, v)
	}
	waitDisks(t, vmL, 5*time.Minute, 1)
	left := time.Since(since)
	if got := len(disks(t, g)); got != before {
		t.Fatalf("%s has %d disks after all were taken away, want %d", vmL, got, before)
	}
	sameRun(t, g, m, boot, start, "with as many disks as a Machine may have")
	for _, v := range vols {
		deleteVolume(t, v)
	}
	record(t, "live-disk-many.json", map[string]any{"disks": len(vols), "arrivedSeconds": arrived.Seconds(), "leftSeconds": left.Seconds()})
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// vmS is the Machine whose VMM dies; it selects cell-b, whose one host is
// the only place it can recover to.
const vmS = "vm-s"

// testSameHostRecovery: a Machine recovers on the SAME host while its dead
// VMM's krbd mapping is still there. vm-s runs on cell-b's only host with a
// writable Ceph volume, its data synced and a write loop running. Its VMM
// is killed (SIGKILL); nothing else is touched, so recovery takes the path
// a VMM crash takes: the computelet reports the machine Terminated after
// its grace, central releases the epoch (the host is alive: no Fence), and
// begins the next one once the host let go of all it had of the old one.
// Cell-b's scheduler can only pick the same host incarnation.
//
// From before the kill until vm-s runs again, the volume's mappings, lock
// owners and watchers are sampled (diskWatch), and the new epoch's objects
// in central and in the cell (epochWatch). The scenario fails unless
//   - the mapping outlived the VMM: else the run proves nothing;
//   - no instance or grant of the new epoch was there, in central or in the
//     cell, while the old mapping still was;
//   - the old mapping was retired by its own Unstage, which vouches for every
//     write, before the new one was made;
//   - there is no Fence, and no client was ever put on Ceph's blocklist;
//   - there was never more than one mapping or lock owner, nor both epochs'
//     clients watching;
//   - the replacement rebooted from the disk with the data and its address,
//     and writes.
//
// What the new epoch showed is recorded
// (artifacts/record/same-host-recovery.json).
func testSameHostRecovery(t *testing.T) {
	cell := harness.CellB
	if len(cell.Hosts) != 1 {
		t.Fatalf("%s has the hosts %v; the scenario needs a cell of one host", cell, cell.Hosts)
	}
	host := cell.Hosts[0]
	apply(t, networkYAML()) // GoldenPath's, when this scenario runs alone
	apply(t, volumeYAML(vmS))
	vol := waitVolume(t, vmS+"-root")
	apply(t, pinnedMachineYAML(vmS, cell.Name))
	m := waitMachine(t, vmS, 10*time.Minute, "vm-s to run on "+host, running(host))
	epoch := m.Status.Epoch
	old := guest(t, vmS)
	ip, mac := address(t, old)
	boot := bootID(t, old)
	hash := writeData(t, old)
	run(t, old, "dd if=/tmp/e2e.blk of=/dev/vda bs=1M seek=64 count=4 oflag=direct conv=notrunc,fsync 2>/dev/null", time.Minute)
	run(t, old, "(while :; do dd if=/dev/urandom of=/dev/vda bs=4k seek=24576 count=16 oflag=direct conv=notrunc 2>/dev/null; done) >/dev/null 2>&1 &", time.Minute)
	incarnation := hostUID(t, cell, host)
	oldAtt := readyGrant(t, vmS+"-root")

	oldMap := onlyMapping(t, vol.Metadata.UID)
	if user := mappingUser(t, host, oldMap.ID); !userOf(user, oldAtt) {
		t.Fatalf("rbd%s is mapped as %s, want a user of epoch %d's attachment %s", oldMap.ID, user, epoch, oldAtt)
	}
	if oldMap.ClientIP() != env.NodeIPs[host] {
		t.Fatalf("the mapping %+v is not %s's (%s)", oldMap, host, env.NodeIPs[host])
	}

	rec := &sameHostRecord{Host: host, HostUID: incarnation, OldEpoch: epoch, OldAttachment: oldAtt, OldMapping: oldMap}
	t.Cleanup(func() { record(t, "same-host-recovery.json", rec) })
	stop := make(chan struct{})
	var wg sync.WaitGroup
	disk := &diskWatch{volume: vol.Metadata.UID, attachment: oldAtt}
	next := &epochWatch{machineUID: m.Metadata.UID, volume: vol.Metadata.UID, above: epoch, oldClient: oldMap.ClientID}
	disk.start(&wg, stop)
	next.start(t, &wg, stop)
	finish := sync.OnceFunc(func() {
		close(stop)
		wg.Wait()
		rec.Mappings, rec.LockOwners, rec.Watchers, rec.OldDevice = disk.mappings, disk.owners, disk.watchers, disk.device
		rec.Seen = next.seen
	})
	t.Cleanup(finish) // before the record's cleanup

	before := osdMapNow(t)
	rec.KilledAt = time.Now()
	killVMM(t, old)
	if left := onlyMapping(t, vol.Metadata.UID); left != oldMap {
		t.Fatalf("after the VMM's death the mapping is %+v, want epoch %d's %+v left behind", left, epoch, oldMap)
	}

	r := waitRecovered(t, vmS, epoch, host)
	rec.RecoveredSeconds = time.Since(rec.KilledAt).Seconds()
	rec.NewEpoch = r.Status.Epoch
	if r.Status.Epoch != epoch+1 {
		t.Errorf("vm-s went from epoch %d to %d; one recovery takes one", epoch, r.Status.Epoch)
	}
	nothingFenced(t, before, vmS, epoch, "the recovery from the VMM's death")

	// The replacement: the same host incarnation, a fresh boot, the data,
	// and a disk that takes writes.
	if uid := hostUID(t, cell, host); uid != incarnation {
		t.Fatalf("%s is another incarnation: Host UID %s, was %s", host, uid, incarnation)
	}
	g := guest(t, vmS)
	if got := boundTo(t, cell, g.ID, r.Status.Epoch); got != incarnation {
		t.Fatalf("epoch %d is bound to the Host UID %s, want %s", r.Status.Epoch, got, incarnation)
	}
	if id := bootID(t, g); id == boot {
		t.Errorf("vm-s kept its boot id %s: its VMM never died", boot)
	}
	if gotIP, gotMAC := address(t, g); gotIP != ip || gotMAC != mac {
		t.Errorf("after the recovery vm-s has %s and %s, want %s and %s", gotIP, gotMAC, ip, mac)
	}
	if got := readData(t, g); got != hash {
		t.Errorf("after the recovery vm-s's data area hashes to %s, want %s", got, hash)
	}
	if wrote := writeData(t, g); wrote != readData(t, g) {
		t.Errorf("what the recovered vm-s wrote does not read back")
	}
	newAtt := readyGrant(t, vmS+"-root")
	newMap := onlyMapping(t, vol.Metadata.UID)
	if user := mappingUser(t, host, newMap.ID); newAtt == oldAtt || !userOf(user, newAtt) || newMap.ClientID == oldMap.ClientID {
		t.Errorf("the replacement's mapping is %+v as %s, want a new client as a user of %s (the old: %+v)", newMap, user, newAtt, oldMap)
	}
	rec.NewAttachment, rec.NewMapping = newAtt, newMap
	finish()

	// Nothing of the new epoch was there with the old mapping, so nothing could
	// stage the volume next to it.
	grant := func(s epochSighting) bool { return s.Kind == "VolumeAttachment" }
	if !slices.ContainsFunc(next.seen, grant) {
		t.Errorf("epoch %d's grant was never seen: when it came proves nothing; seen: %+v", r.Status.Epoch, next.seen)
	}
	for _, s := range next.seen {
		if s.Unread != "" {
			t.Errorf("the mappings could not be read when epoch %d's %s %s was seen in %s: %s", r.Status.Epoch, s.Kind, s.Name, s.Scope, s.Unread)
		}
		if s.OldMapped {
			t.Errorf("epoch %d's %s %s was in %s at %v, while epoch %d's mapping %+v still existed", r.Status.Epoch, s.Kind, s.Name, s.Scope, s.At, epoch, oldMap)
			break
		}
	}
	rec.checkWriters(t)

	// The old mapping's retirement: by its Unstage, which names its client and
	// vouches for its writes, and before the new epoch staged the volume.
	log := volumePluginLog(t, host, rec.KilledAt)
	rec.PluginLog = grep(log, oldAtt, newAtt)
	letGo := slices.IndexFunc(rec.PluginLog, func(l string) bool { return letGoCleanly(l, oldAtt, oldMap.ClientAddr) })
	staged := slices.IndexFunc(rec.PluginLog, func(l string) bool {
		return strings.Contains(l, "msg=staged ") && strings.Contains(l, newAtt)
	})
	if letGo < 0 || staged < letGo {
		t.Errorf("%s's volumeplugin did not log that it let go of %s, its client %s and every write settled, and after that that it staged %s:\n%s", host, oldAtt, oldMap.ClientAddr, newAtt, strings.Join(rec.PluginLog, "\n"))
	}
	waitUser(t, oldAtt, false)

	// vm-s goes with everything it held.
	kubectl(t, "-n", ns, "delete", harness.ResMachine, vmS, "--wait=false")
	eventually(t, 10*time.Minute, "vm-s and its runtime objects to be gone", func() (bool, string, error) {
		left, err := heldBy(vmS, m.Metadata.UID)
		return err == nil && len(left) == 0, fmt.Sprint(left), err
	})
	deleteVolume(t, vmS+"-root")
	hostIsEmpty(t, host)
	waitMappingsOn(t, host, 0)
	nothingFenced(t, before, vmS, r.Status.Epoch, "vm-s's deletion")
}

// sameHostRecord is artifacts/record/same-host-recovery.json.
type sameHostRecord struct {
	Host             string             `json:"host"`
	HostUID          string             `json:"hostUID"`
	OldEpoch         int64              `json:"oldEpoch"`
	NewEpoch         int64              `json:"newEpoch"`
	OldAttachment    string             `json:"oldAttachment"`
	NewAttachment    string             `json:"newAttachment"`
	OldMapping       harness.RBDMapping `json:"oldMapping"`
	NewMapping       harness.RBDMapping `json:"newMapping"`
	KilledAt         time.Time          `json:"killedAt"`
	RecoveredSeconds float64            `json:"recoveredSeconds"`
	// Mappings, LockOwners and Watchers are what the volume had, each
	// distinct state in the order it was seen.
	Mappings   harness.HolderStates `json:"mappings"`
	LockOwners harness.HolderStates `json:"lockOwners"`
	Watchers   harness.HolderStates `json:"watchers"`
	// OldDevice is whether the old attachment had its device-mapper device.
	OldDevice harness.HolderStates `json:"oldDevice"`
	// Seen are the new epoch's objects' states, as they came.
	Seen      []epochSighting `json:"seen"`
	PluginLog []string        `json:"pluginLog"`
}

// checkWriters fails if two clients could have written the volume at any
// sample, or the old client came back after the new one, or if the old epoch
// still had its device when the new mapping was there.
func (r *sameHostRecord) checkWriters(t *testing.T) {
	t.Helper()
	succeeds(t, "mappings", r.Mappings, r.OldMapping, r.NewMapping, true)
	succeeds(t, "lock owners", r.LockOwners, r.OldMapping, r.NewMapping, true)
	succeeds(t, "watchers", r.Watchers, r.OldMapping, r.NewMapping, false)
	deviceGoneFirst(t, r.OldDevice, r.OldAttachment, r.Mappings, r.NewMapping)
}

// succeeds fails unless s, the volume's what, went from the mapping old to the
// mapping next, without both at once and without a way back; with single, one
// client at a time.
func succeeds(t *testing.T, what string, s harness.HolderStates, old, next harness.RBDMapping, single bool) {
	t.Helper()
	for _, wrong := range s.Succession(old.ClientID, next.ClientID, single) {
		t.Errorf("the volume's %s: %s", what, wrong)
	}
}

// deviceGoneFirst fails unless the host of attachment att was seen with the
// attachment's device, the one a guest writes to, and never again once next was
// among mappings. It returns when the device was seen last.
func deviceGoneFirst(t *testing.T, device harness.HolderStates, att string, mappings harness.HolderStates, next harness.RBDMapping) time.Time {
	t.Helper()
	from, _ := mappings.Seen(next.ClientID)
	_, until := device.Seen(att)
	if from.IsZero() || until.IsZero() || !until.Before(from) {
		t.Errorf("the device of %s was there until %v, the new mapping %+v from %v; want both seen, and the device gone first", att, until, next, from)
	}
	return until
}

// diskWatch samples who holds a volume's image: the kernel's mappings
// (every kind node's are the host's), and in Ceph the owners of its
// exclusive lock and its watchers. With attachment, whether that one has its
// device on a host.
type diskWatch struct {
	volume, attachment string
	// mappings are every mapping's clients, writable those whose mapping
	// takes writes.
	mappings, writable, owners, watchers harness.HolderStates
	// device is attachment while it has its device-mapper device, over which
	// its guest writes.
	device harness.HolderStates
}

// start samples until stop closes; the fields are read after wg.
func (d *diskWatch) start(wg *sync.WaitGroup, stop <-chan struct{}) {
	image := harness.CephPool + "/" + d.volume + "/disk"
	loop(wg, stop, 10*time.Millisecond, func() {
		at := time.Now()
		ms, err := mappingsOf(d.volume)
		var clients, writable []string
		for _, m := range ms {
			clients = append(clients, m.ClientID)
			if !m.ReadOnly {
				writable = append(writable, m.ClientID)
			}
		}
		d.mappings.Add(at, clients, err)
		d.writable.Add(at, writable, err)
		if d.attachment == "" {
			return
		}
		var device []string
		devs, err := harness.ListDMDevices("/sys")
		if slices.ContainsFunc(devs, func(v harness.DMDevice) bool { return v.Attachment == d.attachment }) {
			device = []string{d.attachment}
		}
		d.device.Add(time.Now(), device, err)
	})
	loop(wg, stop, 50*time.Millisecond, func() {
		var locks []struct {
			Locker string `json:"locker"`
		}
		err := rbdJSON(&locks, "lock", "ls", image)
		var clients []string
		for _, l := range locks {
			clients = append(clients, strings.Replace(l.Locker, "client.", "client", 1))
		}
		d.owners.Add(time.Now(), clients, err)
	})
	loop(wg, stop, 50*time.Millisecond, func() {
		var status struct {
			Watchers []struct {
				Client int64 `json:"client"`
			} `json:"watchers"`
		}
		err := rbdJSON(&status, "status", image)
		var clients []string
		for _, w := range status.Watchers {
			clients = append(clients, "client"+strconv.FormatInt(w.Client, 10))
		}
		d.watchers.Add(time.Now(), clients, err)
	})
}

// loop runs f every pause until stop closes.
func loop(wg *sync.WaitGroup, stop <-chan struct{}, pause time.Duration, f func()) {
	wg.Go(func() {
		for {
			f()
			select {
			case <-stop:
				return
			case <-time.After(pause):
			}
		}
	})
}

func rbdJSON(into any, args ...string) error {
	out, err := harness.RBD(ctx, append(args, "--format", "json")...)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(out), into)
}

// epochSighting is a state of one of the new epoch's objects:
// where it was read (central or the cell), what it showed, and whether the
// old epoch's mapping still existed when it was seen, or why that could not be
// read.
type epochSighting struct {
	Scope, Kind, Name string
	At                time.Time
	OldMapped         bool
	Unread            string `json:",omitempty"`
	HostUID           string `json:",omitempty"`
	Phase             string `json:",omitempty"`
	Conditions        string `json:",omitempty"`
}

// epochWatch watches the instance and volume grant of a Machine's epochs
// above one, in central and in cell-b. It watches rather than polls: an object
// of the new epoch that came too early would precede the old mapping's retirement
// by a few hundred milliseconds only.
type epochWatch struct {
	machineUID, volume, oldClient string
	above                         int64
	mu                            sync.Mutex
	seen                          []epochSighting
}

// epochObject is an instance or a grant, as far as epochWatch reads it.
type epochObject struct {
	Kind     string       `json:"kind"`
	Metadata harness.Meta `json:"metadata"`
	Spec     struct {
		HostRef *struct {
			UID string `json:"uid"`
		} `json:"hostRef"`
	} `json:"spec"`
	Status struct {
		Phase      string              `json:"phase"`
		Conditions []harness.Condition `json:"conditions"`
	} `json:"status"`
}

// start watches until stop closes; seen is read after wg.
func (w *epochWatch) start(t *testing.T, wg *sync.WaitGroup, stop <-chan struct{}) {
	t.Helper()
	wctx, cancel := context.WithCancel(ctx)
	wg.Go(func() { <-stop; cancel() })
	for scope, kubeconfig := range map[string]string{central.String(): env.Kubeconfig(), harness.CellB.Name: env.CellAdminKubeconfig(harness.CellB)} {
		for _, res := range []string{harness.ResMachineInstance, harness.ResVolumeAttachment} {
			cmd := exec.CommandContext(wctx, "kubectl", "--kubeconfig", kubeconfig, "-n", ns, "get", res,
				"-l", machineUIDLabel+"="+w.machineUID, "--watch", "-o", "json")
			out, err := cmd.StdoutPipe()
			if err == nil {
				err = cmd.Start()
			}
			if err != nil {
				t.Errorf("watching %s in %s: %v", res, scope, err)
				continue
			}
			wg.Go(func() {
				defer func() { _ = cmd.Wait() }()
				for dec := json.NewDecoder(out); ; {
					var o epochObject
					if err := dec.Decode(&o); err != nil {
						if wctx.Err() == nil {
							t.Errorf("the watch of %s in %s ended: %v", res, scope, err)
						}
						return
					}
					w.see(scope, o)
				}
			})
		}
	}
}

// see records o if it is of a new epoch. The mappings are read after o
// came: an old mapping still there then was there while o existed.
func (w *epochWatch) see(scope string, o epochObject) {
	if e, err := strconv.ParseInt(o.Metadata.Labels["runtime.ectobase.dev/epoch"], 10, 64); err != nil || e <= w.above {
		return
	}
	ms, err := mappingsOf(w.volume)
	for i := 0; err != nil && i < 10; i++ { // a mapping that goes meanwhile fails the read
		ms, err = mappingsOf(w.volume)
	}
	s := epochSighting{Scope: scope, Kind: o.Kind, Name: o.Metadata.Name, At: time.Now(), Phase: o.Status.Phase,
		OldMapped: slices.ContainsFunc(ms, func(m harness.RBDMapping) bool { return m.ClientID == w.oldClient })}
	if err != nil {
		s.Unread = err.Error()
	}
	if o.Spec.HostRef != nil {
		s.HostUID = o.Spec.HostRef.UID
	}
	for _, c := range o.Status.Conditions {
		s.Conditions += fmt.Sprintf("%s=%s/%s: %s; ", c.Type, c.Status, c.Reason, c.Message)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seen = append(w.seen, s)
}

// mappingsOf are the krbd mappings of volume uid's image (its RADOS
// namespace), on whatever node.
func mappingsOf(uid string) ([]harness.RBDMapping, error) {
	ms, err := harness.ListRBDMappings("/sys")
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(harness.SuiteMappings(ms), func(m harness.RBDMapping) bool { return m.Namespace != uid }), nil
}

// onlyMapping is volume uid's one mapping.
func onlyMapping(t *testing.T, uid string) harness.RBDMapping {
	t.Helper()
	ms, err := mappingsOf(uid)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 {
		t.Fatalf("the volume %s has %d mappings, want 1: %+v", uid, len(ms), ms)
	}
	return ms[0]
}

// mappingUser is the cephx user (without "client.") of krbd device id: the
// name= option of its config_info, which only root reads.
func mappingUser(t *testing.T, node, id string) string {
	t.Helper()
	out, err := harness.Run(ctx, "docker", "exec", node, "cat", "/sys/bus/rbd/devices/"+id+"/config_info")
	if err != nil {
		t.Fatal(err)
	}
	if f := strings.Fields(out); len(f) > 1 {
		for _, o := range strings.Split(f[1], ",") {
			if u, ok := strings.CutPrefix(o, "name="); ok {
				return u
			}
		}
	}
	t.Fatalf("rbd%s's config_info names no user", id)
	return ""
}

// killVMM kills g's VMM alone (SIGKILL to its unit's main process, once
// that is verified to be cloud-hypervisor) and waits until it is gone.
func killVMM(t *testing.T, g harness.Guest) {
	t.Helper()
	out, err := harness.Run(ctx, "docker", "exec", g.Node, "sh", "-ec", `
pid=$(systemctl show -p MainPID --value "$0")
[ "$pid" -gt 1 ]
grep -q cloud-hyperviso "/proc/$pid/comm"
grep -qF "$0" "/proc/$pid/cgroup"
kill -KILL "$pid"
for i in $(seq 100); do [ -d "/proc/$pid" ] || { echo "killed $pid"; exit 0; }; sleep 0.1; done
echo "$pid is still there" >&2; exit 1`, "ectobase-vm-"+g.ID+".service")
	if err != nil {
		t.Fatalf("killing the VMM of %s on %s: %v\n%s", g.ID, g.Node, err, out)
	}
	t.Logf("%s on %s: %s", g.ID, g.Node, strings.TrimSpace(out))
}

// hostUID is the UID of Host host in its cell: its incarnation.
func hostUID(t *testing.T, c *harness.Cell, host string) string {
	t.Helper()
	var h harness.Host
	if err := env.CellGet(ctx, c, &h, harness.ResHost, host); err != nil {
		t.Fatal(err)
	}
	return h.Metadata.UID
}

// boundTo is the Host UID the cell's copy of vm-s's instance at epoch is
// bound to; uid is its central original's UID.
func boundTo(t *testing.T, c *harness.Cell, uid string, epoch int64) string {
	t.Helper()
	var o epochObject
	if err := env.CellGet(ctx, c, &o, "-n", ns, harness.ResMachineInstance, fmt.Sprintf("%s.e%d", vmS, epoch)); err != nil {
		t.Fatal(err)
	}
	if got := o.Metadata.Labels["runtime.ectobase.dev/central-uid"]; got != uid {
		t.Fatalf("%s's copy of epoch %d is of the instance %s, want %s", c, epoch, got, uid)
	}
	if o.Spec.HostRef == nil {
		return ""
	}
	return o.Spec.HostRef.UID
}

// volumePluginLog is the log of host's ceph volumeplugin since when.
func volumePluginLog(t *testing.T, host string, since time.Time) string {
	t.Helper()
	pod := strings.TrimSpace(kubectl(t, "-n", harness.SystemNamespace, "get", "pods", "-l", "app.kubernetes.io/component=volumeplugin",
		"--field-selector", "spec.nodeName="+host, "-o", "name"))
	return kubectl(t, "-n", harness.SystemNamespace, "logs", pod, "--since-time", since.UTC().Format(time.RFC3339))
}

// letGoCleanly reports whether the volumeplugin's log line says that it let go of
// attachment att, whose client had the address client, with every write the
// guest was told is done flushed and every request answered.
func letGoCleanly(line, att, client string) bool {
	for _, want := range []string{`msg="let go of the attachment"`, "attachment=" + att, client, "unsure=false", "unsettled=false"} {
		if !strings.Contains(line, want) {
			return false
		}
	}
	return true
}

// grep are the lines of s that contain any of subs.
func grep(s string, subs ...string) []string {
	var out []string
	for line := range strings.Lines(s) {
		if slices.ContainsFunc(subs, func(sub string) bool { return strings.Contains(line, sub) }) {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

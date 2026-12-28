// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/bench"
	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const (
	// vmL is the Machine that migrates live, on cell-a; vmP its peer on
	// cell-b, a third host, so that every packet between them crosses the
	// fabric before and after the move.
	vmL = "vm-l"
	vmP = "vm-p"

	// pingInterval is the peer's: an outage is measured in steps of it.
	pingInterval = 100 * time.Millisecond
	// maxOutage bounds the network outage: far above what a move takes, and
	// far below the guest's boot.
	maxOutage = 15 * time.Second
	// minWrites is how many journal records each part of the move (before,
	// during, after) must have.
	minWrites = 20
)

// TestLiveMigration is the experimental scenario: live migrations by the real control
// plane, with cloud-hypervisor, Ceph and evpn together, inside a cell and between two. It
// is not part of the default suite (TestE2E) and needs an environment made with the
// opt-in (make e2e-live-migration, harness.LiveMigrationEnv).
func TestLiveMigration(t *testing.T) {
	if !env.LiveMigration {
		t.Fatalf("live migration is off in this environment; %s=1 makes one with it (make e2e-live-migration)", harness.LiveMigrationEnv)
	}
	runScenarios(t, []scenario{
		{"LiveMigration", testLiveMigration},
		{"LiveDisk", testLiveDisk},
		{"LiveDiskKilledRuntime", testKilledWhilePlugging},
		{"LiveDiskKeptByGuest", testGuestKeepsDisk},
		{"LiveDiskAsManyAsAllowed", testAsManyDisks},
		{"LiveInterface", testLiveInterface},
		{"LiveMigrationHeldSource", testHeldSource},
		{"LiveMigrationBetweenCells", testLiveBetweenCells},
		{"Cleanup", func(t *testing.T) { cleanup(t, vmL, vmP) }},
	})
}

// TestLiveMigrationRefused is the other side, on a default environment: an
// explicit Live request is Blocked, naming what refuses it, and nothing
// starts. By hand, on a kept environment: make e2e-test
// E2E_RUN='^TestLiveMigrationRefused$$'.
func TestLiveMigrationRefused(t *testing.T) {
	if env.LiveMigration {
		t.Fatalf("live migration is on in this environment; the scenario needs one without %s", harness.LiveMigrationEnv)
	}
	runScenarios(t, []scenario{
		{"LiveMigrationRefused", testLiveMigrationRefused},
		{"Cleanup", func(t *testing.T) { cleanup(t, vmL) }},
	})
}

// testLiveMigrationRefused
// (https://ectobase.dev/operate/live-migration/#live-migration-capabilities): Live is Blocked with every failing term, no attempt, no
// Fence, no new epoch, and the guest runs on.
func testLiveMigrationRefused(t *testing.T) {
	apply(t, networkYAML())
	apply(t, volumeYAML(vmL))
	waitVolume(t, vmL+"-root")
	apply(t, pinnedMachineYAML(vmL, harness.CellA.Name))
	m := waitMachine(t, vmL, 10*time.Minute, vmL+" to run on cell-a", running(cellHosts(t, "cell-a")...))
	g := guest(t, vmL)
	address(t, g)
	boot := bootID(t, g)
	requestMigration(t, vmL, m.Status.Epoch, "Live")
	var why string
	waitMachine(t, vmL, 2*time.Minute, "the Live request to be Blocked", func(m harness.Machine) (bool, error) {
		if st := m.Status.Migration; st != nil && st.Phase != "" {
			return false, fmt.Errorf("an attempt started: %+v", st)
		}
		c := harness.ConditionOf(m.Status.Conditions, "Migration")
		if c == nil || c.Reason != "Blocked" {
			return false, nil
		}
		why = c.Message
		return true, nil
	})
	for _, want := range []string{"Live was asked for, but", "does not support writer handoff (eri.ectobase.dev/volume-writer-handoff)", "does not support live migration: its MachineRuntime lacks"} {
		if !strings.Contains(why, want) {
			t.Errorf("the Machine is Blocked with %q; want it to name %q", why, want)
		}
	}
	time.Sleep(15 * time.Second) // more than a resync: nothing starts later either
	now := machine(t, vmL)
	if st := now.Status.Migration; now.Status.Epoch != m.Status.Epoch || now.Status.ExecutionEpoch != m.Status.ExecutionEpoch || now.Status.Host != m.Status.Host || (st != nil && st.Phase != "") {
		t.Errorf("after the refusal %s is %s; want it at epoch %d of %d on %s with no attempt", vmL, statusOf(now), m.Status.ExecutionEpoch, m.Status.Epoch, m.Status.Host)
	}
	if fs := fencesOf(t, vmL); len(fs) != 0 {
		t.Errorf("the refused request left the Fences %v", fs)
	}
	if id := bootID(t, g); id != boot {
		t.Errorf("%s rebooted across the refusal", vmL)
	}
	record(t, "live-migration-refused.json", map[string]any{"message": why})
}

// testLiveMigration: vm-l, writing to its boot disk all the while, moves
// between cell-a's two hosts because its host is drained. The cell does that by itself:
// central has no part in it, and only learns the run's new epoch.
//
// What must hold, and what shows it:
//   - every write the disk acknowledged is on it, once and in order: the
//     journal (harness.CheckJournal), read from Ceph past every mapping,
//     against the list in the guest's memory, with records from before,
//     during and after the move;
//   - the guest never stopped being the same: boot id, and the counters of
//     its writer and its ticker, which live in memory;
//   - vm-p, on a third host, reaches it at the same IP and MAC; the longest
//     time without an answer is the outage;
//   - at no time two running guests: the vCPU threads' CPU time of both
//     VMMs, sampled in the host's /proc (moveWatch);
//   - at no time two writers: the target's mapping takes no write until the
//     source let go. The hosts and Ceph show that, not central: the source's
//     device and its writable mapping are gone before the target's is there,
//     and the image's lock and watch pass from the one client to the other;
//   - the source let go by itself: its volumeplugin vouches for every write,
//     and no client was ever on Ceph's blocklist. A source that does not let
//     go in time is cut off, which is another case (testHeldSource) and fails
//     this one;
//   - a user who has vm-l's console open is told that the run is over, gets it again at the
//     target, and types into the same guest;
//   - the source's mapping, device, user, units and tap go;
//   - it was live: the attempt in the record of who runs it (the cell's, or central's
//     of a move between cells), the source's report of that attempt, no Fence.
//
// Everything seen is recorded in
// artifacts/record/live-migration-<UTC time>.json.
func testLiveMigration(t *testing.T) {
	apply(t, networkYAML())
	apply(t, volumeYAML(vmL)+"---\n"+volumeYAML(vmP))
	waitVolume(t, vmL+"-root")
	waitVolume(t, vmP+"-root")
	apply(t, pinnedMachineYAML(vmL, harness.CellA.Name)+"---\n"+pinnedMachineYAML(vmP, harness.CellB.Name))
	m := waitMachine(t, vmL, 10*time.Minute, vmL+" to run on cell-a", running(cellHosts(t, "cell-a")...))
	waitMachine(t, vmP, 10*time.Minute, vmP+" to run on cell-b", running(cellHosts(t, "cell-b")...))
	to := otherCellAHost(t, m.Status.Host)
	undrain := func() {}
	withinCell = movesLive(t, m, to, "live-migration", func() { undrain = drainHost(t, m.Status.Host) })
	undrain()
}

// withinCell is what testLiveMigration recorded, for testLiveBetweenCells to compare.
var withinCell *moveRecord

// testLiveBetweenCells is testLiveMigration from cell-a to cell-b, because vm-l's
// operator asks for it in central: all that holds there holds here. The model is core's
// simulated scenario cells-live, with real guests, Ceph and evpn here. It runs last, as
// the held source needs vm-l in cell-a. vm-p goes offline to cell-a's other host first,
// so that the two are on different hosts before and after the move.
//
// Besides:
//   - who has the Machine: cell-a before the move, by central's word and its own, nobody
//     while the guest is on its way, and cell-b after it (isDelegatedTo, checkHandover);
//   - the source gave the Machine up and the target took it over, each in its cell's own
//     record, and cell-b did not say so while the source's guest still ran;
//   - nothing of vm-l stays in cell-a: no instance, grant or allocation in the cell's API,
//     and none of its attachments at evpn; and each cell can read only what is its own
//     (isolatedMigratedGrants).
//
// What is seen of both cells at once, and what is not, is in the record (Seen).
func testLiveBetweenCells(t *testing.T) {
	uid, run := liveBetweenCells(t, "live-migration-between-cells")
	onlyAtEvpn(t, uid, run)
}

// liveBetweenCells is testLiveBetweenCells with any network. Its record is named
// name-<UTC time>. It returns vm-l's UID and the epoch of its run at the target.
func liveBetweenCells(t *testing.T, name string) (uid string, run int64) {
	t.Helper()
	m := waitMachine(t, vmL, 10*time.Minute, vmL+" to run on cell-a", running(cellHosts(t, harness.CellA.Name)...))
	to := cellHosts(t, harness.CellB.Name)[0]
	peerToCellA(t, m.Status.Host, to)
	m = isDelegatedTo(t, vmL, harness.CellA)

	before := fmt.Sprintf("%s.e%d", vmL, m.Status.Epoch)
	oldGrants := grantsOfInstance(t, before)
	rec := movesLive(t, m, to, name, func() { moveToCell(t, vmL, m.Status.Epoch, "Live", harness.CellB) })
	rec.checkHandover(t, harness.CellA, harness.CellB)
	isDelegatedTo(t, vmL, harness.CellB)
	isolatedMigratedGrants(t, before, oldGrants, fmt.Sprintf("%s.e%d", vmL, rec.TargetEpoch))
	nothingInCell(t, harness.CellA, m.Metadata.UID)
	if w := withinCell; w != nil {
		t.Logf("downtime %.3f s between the cells, %.3f s within cell-a; the peer's outage %.1f s and %.1f s; the whole move %.1f s and %.1f s",
			rec.DowntimeSeconds, w.DowntimeSeconds, rec.OutageSeconds, w.OutageSeconds, rec.DurationSeconds, w.DurationSeconds)
	}
	return m.Metadata.UID, rec.TargetRun
}

// peerToCellA moves vm-p offline from cell-b's host b to cell-a's host that is not a,
// so that it is on neither side of a move from a to b.
func peerToCellA(t *testing.T, a, b string) {
	t.Helper()
	p, old := machine(t, vmP), guest(t, vmP)
	moveToCell(t, vmP, p.Status.Epoch, "Offline", harness.CellA)
	if p = waitMigrated(t, vmP, p.Status.Epoch, cellHosts(t, harness.CellA.Name)...); p.Status.Host == a {
		moveWithin(t, vmP) // the cell fills the fuller host first
	}
	instanceGone(t, b, old.ID, 5*time.Minute)
	hostIsEmpty(t, b)
}

// nothingInCell waits until c's API has nothing of Machine uid: no instance, no grant,
// and no entry in a host's allocations.
func nothingInCell(t *testing.T, c *harness.Cell, uid string) {
	t.Helper()
	eventually(t, 5*time.Minute, c.Name+" to have nothing of Machine "+uid, func() (bool, string, error) {
		var left []string
		for _, res := range []string{harness.ResMachineInstance, harness.ResNetworkAttachment, harness.ResVolumeAttachment} {
			out, err := env.RuntimeKubectl(ctx, c, "-n", ns, "get", res, "-l", machineUIDLabel+"="+uid, "-o", "name")
			if err != nil {
				return false, "", err
			}
			left = append(left, strings.Fields(out)...)
		}
		var records harness.List[struct {
			Metadata harness.Meta `json:"metadata"`
			Spec     struct {
				Entries []struct {
					MachineUID string `json:"machineUID"`
				} `json:"entries"`
			} `json:"spec"`
		}]
		if err := env.CellGet(ctx, c, &records, harness.ResHostAllocation); err != nil {
			return false, "", err
		}
		for _, r := range records.Items {
			for _, e := range r.Spec.Entries {
				if e.MachineUID == uid {
					left = append(left, "an allocation on "+r.Metadata.Name)
				}
			}
		}
		return len(left) == 0, fmt.Sprint(left), nil
	})
}

// onlyAtEvpn waits until the attachment of epoch is the only one of Machine uid that
// evpn's record of its interface does not show as released, and fails if one was fenced.
func onlyAtEvpn(t *testing.T, uid string, epoch int64) {
	t.Helper()
	eventually(t, time.Minute, fmt.Sprintf("evpn to have only epoch %d of Machine %s attached", epoch, uid), func() (bool, string, error) {
		var l harness.List[struct {
			Spec struct {
				MachineID   string `json:"machineID"`
				Attachments []struct {
					Epoch    int64  `json:"epoch"`
					Node     string `json:"node"`
					Released bool   `json:"released"`
					Fenced   bool   `json:"fenced"`
				} `json:"attachments"`
			} `json:"spec"`
		}]
		if err := env.Get(ctx, &l, "-A", harness.ResFabricSubject); err != nil {
			return false, "", err
		}
		attached, wrong := 0, false
		state := ""
		for _, r := range l.Items {
			if r.Spec.MachineID != uid {
				continue
			}
			state += fmt.Sprintf("%+v", r.Spec.Attachments)
			for _, a := range r.Spec.Attachments {
				if a.Fenced {
					t.Fatalf("evpn fenced an attachment of a live move: %+v", a)
				}
				if !a.Released {
					attached++
					wrong = wrong || a.Epoch != epoch
				}
			}
		}
		return attached == 1 && !wrong, state, nil
	})
}

// movesLive moves m, which is vm-l and runs, to the host to, by calling request, and
// fails unless all holds that testLiveMigration names. What it saw is recorded in
// artifacts/record/<name>-<UTC time>.json, and returned.
//
// Inside a cell the move is the cell's own: the next run, with central's assignment as it
// was. To another cell it is central's, with a new assignment (oneMove).
func movesLive(t *testing.T, m harness.Machine, to, name string, request func()) *moveRecord {
	t.Helper()
	vol := waitVolume(t, vmL+"-root")
	from, epoch := m.Status.Host, m.Status.Epoch
	src, peer := guest(t, vmL), guest(t, vmP)
	ip, mac := address(t, src)
	address(t, peer)
	ping(t, peer, ip)
	supportsLive(t, vmL, epoch)
	boot := bootID(t, src)
	oldAtt := attachmentOf(t, vmL+"-root", src)
	oldMap := onlyMapping(t, vol.Metadata.UID)
	if user := mappingUser(t, from, oldMap.ID); !userOf(user, oldAtt) || oldMap.ReadOnly || !mappedOn(t, from, oldMap) {
		t.Fatalf("%s's mapping is %+v as %s; want a writable one of %s as a user of %s", vmL, oldMap, user, from, oldAtt)
	}

	startJournal(t, src)
	run(t, peer, fmt.Sprintf("rm -f /tmp/live.ping; ping -i %.1f %s >/tmp/live.ping 2>&1 & echo $! >/tmp/live.pid", pingInterval.Seconds(), ip), time.Minute)

	cells := []*harness.Cell{cellOf(t, from)}
	if c := cellOf(t, to); c != cells[0] {
		cells = append(cells, c)
	}
	rec := &moveRecord{From: from, To: to, FromCell: cells[0].Name, ToCell: cells[len(cells)-1].Name, Seen: seenAtOnce,
		IP: ip, MAC: mac, BootID: boot, SourceEpoch: epoch, SourceRun: src.Epoch, SourceAttachment: oldAtt, SourceMapping: oldMap}
	if len(cells) > 1 {
		rec.within(withinCell)
	}
	t.Cleanup(func() { record(t, name+"-"+time.Now().UTC().Format("20060102T150405Z")+".json", rec) })
	w := watchMove(t, m.Metadata.UID, vol.Metadata.UID, src, oldAtt, cells...)
	t.Cleanup(func() { w.finish(rec) }) // before the record's cleanup
	time.Sleep(3 * time.Second)

	before := osdMapNow(t)
	requested, clockAt := guestClock(t, src), time.Now()
	// After guestClock: each command of the suite takes the console over.
	console := openConsole(t, consoleUser(t, "console-user", "get", "create"), vmL)
	console.runs(t, `echo "before $(`+readBootID+`)"`, "before "+boot)
	rec.RequestedAt = time.Now()
	requested += rec.RequestedAt.Sub(clockAt).Seconds()
	request()
	var r harness.Machine
	if len(cells) == 1 {
		r = waitNextRun(t, m, to)
	} else {
		r = waitMigrated(t, vmL, epoch, to)
		oneMove(t, m, r)
	}
	dst := guest(t, vmL)
	rec.TargetEpoch, rec.TargetRun = r.Status.Epoch, dst.Epoch

	// The source goes: its units, tap, mapping and user, and nothing is owed
	// for it.
	instanceGone(t, from, src.ID, 5*time.Minute)
	hostIsEmpty(t, from)
	waitMappingsOn(t, from, 0)
	waitUser(t, oldAtt, false)
	if left, err := handoverFences(oldAtt); err != nil || len(left) != 0 {
		t.Errorf("the volumeprovider holds fence obligations of the source: %+v (%v); its host let go", left, err)
	}
	rec.SourceGoneSeconds = time.Since(rec.RequestedAt).Seconds()

	// The guest runs on at the target.
	console.sees(t, "is over")
	console.sees(t, "the console is open again")
	console.runs(t, `echo "after $(`+readBootID+`)"`, "after "+boot)
	console.leave(t)
	time.Sleep(5 * time.Second)
	if id := bootID(t, dst); id != boot {
		t.Errorf("%s's boot id went from %s to %s: it rebooted", vmL, boot, id)
	}
	if gotIP, gotMAC := address(t, dst); gotIP != ip || gotMAC != mac {
		t.Errorf("after the move %s has %s and %s, want %s and %s", vmL, gotIP, gotMAC, ip, mac)
	}
	ping(t, peer, ip)
	out := run(t, peer, `kill -INT $(cat /tmp/live.pid); sleep 1; tail -n 3 /tmp/live.ping; `+harness.PingGapsScript("/tmp/live.ping", pingInterval.Seconds()), time.Minute)
	rec.pings(t, out)
	w.finish(rec)

	// The journal, from Ceph itself.
	entries := rec.endJournal(t, dst, vol.Metadata.UID)
	rec.Blocklisted = blocklistedSince(t, before)
	rec.checkGuests(t)
	rec.checkJournal(t, entries, requested)

	newAtt := attachmentOf(t, vmL+"-root", dst)
	newMap := onlyMapping(t, vol.Metadata.UID)
	if user := mappingUser(t, to, newMap.ID); newAtt == oldAtt || !userOf(user, newAtt) || newMap.ReadOnly || !mappedOn(t, to, newMap) {
		t.Errorf("the target's mapping is %+v as %s; want a writable one of %s as a user of %s, not %s", newMap, user, to, newAtt, oldAtt)
	}
	rec.TargetAttachment, rec.TargetMapping = newAtt, newMap
	rec.checkWriters(t)
	if g := writeData(t, dst); g != readData(t, dst) {
		t.Errorf("what %s wrote at the target does not read back", vmL)
	}

	rec.Logs = map[string][]string{
		"volumeprovider":      grep(podLog(t, harness.ProvidersNamespace, "volumeprovider", "", rec.RequestedAt), oldAtt, newAtt),
		"volumeplugin source": grep(volumePluginLog(t, from, rec.RequestedAt), oldAtt),
		"volumeplugin target": grep(volumePluginLog(t, to, rec.RequestedAt), newAtt),
		"relay source":        relayLog(t, from, src.ID),
		"relay target":        relayLog(t, to, dst.ID),
	}
	rec.checkAttempt(t, m, r, src.ID, dst.ID)
	return rec
}

// supportsLive fails unless each of central's grants for Machine name's assignment of
// epoch can be held from two hosts, by its class and by its provider: the network
// provider's part of the opt-in shows only here.
func supportsLive(t *testing.T, name string, epoch int64) {
	t.Helper()
	eventually(t, time.Minute, "the grants of "+name+" to allow live migration", func() (bool, string, error) {
		var state []string
		ok := true
		for _, res := range []string{harness.ResNetworkAttachment, harness.ResVolumeAttachment} {
			var l harness.List[moveObject]
			if err := env.Get(ctx, &l, "-n", ns, res); err != nil {
				return false, "", err
			}
			n := 0
			for _, g := range l.Items {
				if !strings.HasPrefix(g.Metadata.Name, fmt.Sprintf("%s.e%d.", name, epoch)) {
					continue
				}
				n++
				ok = ok && g.Status.LiveMigration
				state = append(state, fmt.Sprintf("%s: liveMigration %v %s", g.Metadata.Name, g.Status.LiveMigration, g.Status.LiveMigrationRefusal))
			}
			ok = ok && n == 1
		}
		return ok, strings.Join(state, "; "), nil
	})
}

// fenceObligations are all of the volumeprovider's fence obligations.
func fenceObligations() ([]harness.FenceObligation, error) {
	out, err := env.FenceCLI(ctx, "list")
	if err != nil {
		return nil, err
	}
	return harness.ParseFenceList(out)
}

// handoverFences are the volumeprovider's fence obligations of the attachments atts,
// live migrations' sources: from the Fence of a source that did not let go
// (LiveHandover), or, of a provider before release statements, from every
// handoff (WriterHandoff). The benchmark reads both.
func handoverFences(atts ...string) ([]harness.FenceObligation, error) {
	all, err := fenceObligations()
	return slices.DeleteFunc(all, func(o harness.FenceObligation) bool {
		return !slices.Contains(atts, strings.TrimPrefix(o.Holder, "attachment/")) || (o.Reason != harness.LiveHandover && o.Reason != "WriterHandoff")
	}), err
}

// guestClock is the guest's uptime, in seconds.
func guestClock(t *testing.T, g harness.Guest) float64 {
	t.Helper()
	f := strings.Fields(run(t, g, "cat /proc/uptime", time.Minute))
	if len(f) == 0 {
		t.Fatalf("%s printed no uptime", g.ID)
	}
	up, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		t.Fatal(err)
	}
	return up
}

// relayLog is what the relay of instance uid's memory stream logged on node.
func relayLog(t *testing.T, node, uid string) []string {
	t.Helper()
	out, err := harness.Run(ctx, "docker", "exec", node, "journalctl", "--no-pager", "-o", "cat", "-u", "ectobase-vm-"+uid+":relay*")
	if err != nil {
		t.Fatal(err)
	}
	return grep(endpointToken.ReplaceAllString(string(out), "$1<token>"), "migration relay")
}

// podLog is the log of the pods of component in namespace, on node unless
// it is empty, since when.
func podLog(t *testing.T, namespace, component, node string, since time.Time) string {
	t.Helper()
	args := []string{"-n", namespace, "get", "pods", "-l", "app.kubernetes.io/component=" + component, "-o", "name"}
	if node != "" {
		args = append(args, "--field-selector", "spec.nodeName="+node)
	}
	var log string
	for _, pod := range strings.Fields(kubectl(t, args...)) {
		log += kubectl(t, "-n", namespace, "logs", pod, "--since-time", since.UTC().Format(time.RFC3339))
	}
	return endpointToken.ReplaceAllString(log, "$1<token>")
}

// endpointToken is the one-time token in a migration target's endpoint.
var endpointToken = regexp.MustCompile(`(ch-migrate://[^/\s"]+/)[^\s",}]+`)

// moveRecord is artifacts/record/live-migration-<time>.json.
type moveRecord struct {
	From, To         string
	FromCell, ToCell string `json:",omitempty"`
	Seen             string `json:",omitempty"`
	IP, MAC, BootID  string
	// SourceEpoch and TargetEpoch are those of central's assignments, which are one
	// for a move inside a cell, and SourceRun and TargetRun those of the two runs.
	SourceEpoch, TargetEpoch           int64
	SourceRun, TargetRun               int64
	AttemptID                          string
	SourceAttachment, TargetAttachment string
	SourceMapping, TargetMapping       harness.RBDMapping

	RequestedAt time.Time
	// DurationSeconds is from the request until central showed the migration
	// Succeeded, or, of a move inside a cell, until that showed the next run Running;
	// SourceGoneSeconds until nothing of the source was left.
	DurationSeconds, SourceGoneSeconds float64
	// SourceStoppedAt and TargetStartedAt are when the source's vCPUs last
	// ran and the target's first; DowntimeSeconds is between them.
	SourceStoppedAt, TargetStartedAt time.Time
	DowntimeSeconds                  float64
	// WithinCell is, of a move between cells, the same VM's move within a cell just
	// before, to compare.
	WithinCell                   *moveTimes `json:",omitempty"`
	SourceRan, TargetRan         []harness.Span
	SourceSamples, TargetSamples int
	// LongestSampleGapSeconds is the longest time in which neither VMM was
	// looked at.
	LongestSampleGapSeconds float64

	// PingsSent and PingsAnswered are the peer's, LongestLost the longest
	// run of unanswered ones. OutageSeconds is the longest time the peer got
	// no answer at all: it includes the pause, whose packets the target's
	// host holds and the guest answers late (SlowestPingMS).
	PingsSent, PingsAnswered, LongestLost int
	OutageSeconds, SlowestPingMS          float64

	Journal                                 harness.JournalEnd
	WritesBefore, WritesDuring, WritesAfter int

	// The volume's mappings (all, and the writable ones), its lock's owners
	// and its watchers, and whether the source had its device, each distinct
	// state in the order it was seen.
	Mappings, Writable, LockOwners, Watchers, SourceDevice harness.HolderStates
	// Clients is what each mapping's client was: writable, read-only, without a device.
	Clients harness.MappingStates
	// SourceDeviceUntil is when the source's device was seen last,
	// TargetWritableFrom when the target's writable mapping was seen first.
	SourceDeviceUntil, TargetWritableFrom time.Time
	// Blocklisted are the clients of hosts that the move put on Ceph's
	// blocklist, by its OSD maps.
	Blocklisted []bench.BlocklistedClient

	// Phases are the attempt's: central's, or the steps of the cell's record.
	Phases []string
	Events []moveEvent
	Logs   map[string][]string
}

// moveTimes are the times of a move that a person compares first.
type moveTimes struct{ DurationSeconds, DowntimeSeconds, OutageSeconds, SlowestPingMS float64 }

// within puts the times of w, if any, beside r's.
func (r *moveRecord) within(w *moveRecord) {
	if w != nil {
		r.WithinCell = &moveTimes{w.DurationSeconds, w.DowntimeSeconds, w.OutageSeconds, w.SlowestPingMS}
	}
}

// seenAtOnce says, in a record, which of its observations have one clock and one look
// for the source and the target, whatever cells they are in, and which have not.
const seenAtOnce = "All hosts are nodes on one machine. SourceRan/TargetRan, Mappings/Writable and SourceDevice are samples of that machine's /proc and /sys, " +
	"which show the hosts of both cells; a pass looks at the source first and then at the target, every 10 ms or later (LongestSampleGapSeconds). " +
	"LockOwners and Watchers are Ceph's own answers. Events come from a watch of central and one of each cell's API: " +
	"their times are those of arrival, so they do not show the order of what happened in two of them."

// pings reads the peer's ping: its summary and harness.PingGapsScript's line.
func (r *moveRecord) pings(t *testing.T, out string) {
	t.Helper()
	tx, rx, ok := harness.PingCount(out)
	lost, silence, slowest, found := harness.ParsePingGaps(out)
	if !ok || !found || tx < 50 {
		t.Fatalf("the peer's pings across the move: %q", out)
	}
	r.PingsSent, r.PingsAnswered, r.LongestLost, r.OutageSeconds, r.SlowestPingMS = tx, rx, lost, silence, slowest
	if r.OutageSeconds > maxOutage.Seconds() {
		t.Errorf("the peer could not reach %s for %.1f s, more than %v", vmL, r.OutageSeconds, maxOutage)
	}
}

// startJournal starts the guest's journal (harness.StartJournalScripts) and
// waits until it has enough records. It is also the guest's load: one that idles
// uses too little CPU time for harness.Executing to see that it runs.
func startJournal(t *testing.T, g harness.Guest) {
	t.Helper()
	for _, line := range harness.StartJournalScripts() {
		run(t, g, line, time.Minute)
	}
	eventually(t, time.Minute, "the journal to fill", func() (bool, string, error) {
		out := run(t, g, harness.JournalProgressScript, time.Minute)
		f := strings.Fields(out)
		if len(f) != 2 {
			return false, out, nil
		}
		n, _ := strconv.Atoi(f[0])
		return n >= 5*minWrites, out, nil
	})
}

// endJournal stops the journal in g and compares its list with volume uid as
// Ceph itself has it: it fails unless every write that the disk acknowledged is
// there, once and in order.
func (r *moveRecord) endJournal(t *testing.T, g harness.Guest, uid string) []harness.JournalEntry {
	t.Helper()
	end, err := harness.ParseJournalEnd(run(t, g, harness.StopJournalScript, time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := harness.ReadJournal(ctx, uid, end.Records)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := harness.CheckJournal(raw, end)
	if err != nil {
		t.Errorf("the disk after the move: %v", err)
	}
	r.Journal = end
	return entries
}

// checkGuests fails unless the source's guest executed up to one moment and
// the target's only after it.
func (r *moveRecord) checkGuests(t *testing.T) {
	t.Helper()
	if len(r.SourceRan) == 0 || len(r.TargetRan) == 0 {
		t.Fatalf("the vCPU samples show no execution on one side: source %+v (%d samples), target %+v (%d samples)", r.SourceRan, r.SourceSamples, r.TargetRan, r.TargetSamples)
	}
	r.SourceStoppedAt, r.TargetStartedAt = r.SourceRan[len(r.SourceRan)-1].Last, r.TargetRan[0].First
	r.DowntimeSeconds = r.TargetStartedAt.Sub(r.SourceStoppedAt).Seconds()
	if !r.SourceStoppedAt.Before(r.TargetStartedAt) {
		t.Errorf("two running guests: the source's vCPUs ran until %v, the target's from %v", r.SourceStoppedAt, r.TargetStartedAt)
	}
	if r.LongestSampleGapSeconds > 0.5 {
		t.Errorf("the vCPUs were not looked at for %.2f s", r.LongestSampleGapSeconds)
	}
}

// checkJournal fails unless one process of one boot wrote every record, and
// enough of them before the request (at the guest's uptime requested),
// during the move and after it.
func (r *moveRecord) checkJournal(t *testing.T, entries []harness.JournalEntry, requested float64) {
	t.Helper()
	switched := requested + r.SourceStoppedAt.Sub(r.RequestedAt).Seconds()
	for i, e := range entries {
		if e.BootID != r.BootID || e.PID != entries[0].PID || (i > 0 && e.Uptime < entries[i-1].Uptime) {
			t.Errorf("record %d is by process %d of boot %s at uptime %.2f; want process %d of boot %s, in time order", e.Seq, e.PID, e.BootID, e.Uptime, entries[0].PID, r.BootID)
			break
		}
		switch {
		case e.Uptime <= requested:
			r.WritesBefore++
		case e.Uptime <= switched:
			r.WritesDuring++
		default:
			r.WritesAfter++
		}
	}
	if min(r.WritesBefore, r.WritesDuring, r.WritesAfter) < minWrites {
		t.Errorf("%d writes before, %d during and %d after the move; want at least %d each", r.WritesBefore, r.WritesDuring, r.WritesAfter, minWrites)
	}
	if r.Journal.Broken != 0 || r.Journal.Ticks == 0 {
		t.Errorf("the guest's in-memory counter: %d ticks, %d out of sequence", r.Journal.Ticks, r.Journal.Broken)
	}
}

// checkWriters fails if two clients could have written the volume at any
// sample, or if the source did not let go of it by itself. A guest writes to its
// attachment's device, and that to a writable mapping, which owns the image's
// lock: the source must have lost all three for good before the target had one.
func (r *moveRecord) checkWriters(t *testing.T) {
	t.Helper()
	if s := r.Mappings; s.Samples == 0 || len(s.States) < 2 {
		t.Errorf("the volume's mappings: %d samples, states %+v (last error: %s); the handoff was not seen", s.Samples, s.States, s.LastError)
	}
	for _, wrong := range r.Writable.Succession(r.SourceMapping.ClientID, r.TargetMapping.ClientID, true) {
		t.Errorf("the volume's writable mappings: %s; its clients: %v", wrong, r.Clients)
	}
	succeeds(t, "lock owners", r.LockOwners, r.SourceMapping, r.TargetMapping, true)
	succeeds(t, "watchers", r.Watchers, r.SourceMapping, r.TargetMapping, false)
	r.TargetWritableFrom, _ = r.Writable.Seen(r.TargetMapping.ClientID)
	r.SourceDeviceUntil = deviceGoneFirst(t, r.SourceDevice, r.SourceAttachment, r.Writable, r.TargetMapping)
	if !r.SourceDeviceUntil.Before(r.TargetStartedAt) {
		t.Errorf("the target ran at %v, and the source had its device until %v", r.TargetStartedAt, r.SourceDeviceUntil)
	}
	if len(r.Blocklisted) != 0 {
		t.Errorf("the move put clients on Ceph's blocklist: %+v (the source's was %s); the source did not let go by itself, or not within the volumeprovider's deadline", r.Blocklisted, r.SourceMapping.ClientAddr)
	}
}

// checkAttempt fails unless what central and the cells showed is one live attempt that
// succeeded, by the record of who ran it, and the source's host and the volumeprovider
// say that the source let go.
func (r *moveRecord) checkAttempt(t *testing.T, before, after harness.Machine, srcUID, dstUID string) {
	t.Helper()
	if fs := fencesOf(t, vmL); len(fs) != 0 {
		t.Errorf("the move left the Fences %v; a live migration fences no epoch", fs)
	}
	if r.FromCell == r.ToCell {
		r.attemptInCell(t)
	} else {
		r.attemptOfCentral(t, before, after)
	}
	var reported, received, promotedNet, promotedVol, released bool
	for _, e := range r.Events {
		switch {
		case e.Kind == "MachineInstance" && e.CentralUID == srcUID && e.Report != nil:
			reported = reported || (e.Report.AttemptID == r.AttemptID && e.Report.Phase == "Succeeded")
		case e.Kind == "MachineInstance" && e.CentralUID == dstUID:
			received = received || harness.IsTrue(e.Conditions, "MigrationTargetReady")
		case e.Kind == "NetworkAttachment" && e.Epoch == r.TargetRun:
			promotedNet = promotedNet || e.PromotedEpoch == r.TargetRun
		case e.Kind == "VolumeAttachment" && e.Epoch == r.TargetRun:
			promotedVol = promotedVol || harness.VolumePromoted(e.GrantEpoch, e.PromotedEpoch)
			released = released || (e.Handover != nil && *e.Handover == volumeHandover{Source: "Released", Complete: true})
		}
	}
	if r.DurationSeconds <= 0 {
		t.Errorf("the move took %.3f s from the request until its end was shown", r.DurationSeconds)
	}
	for what, ok := range map[string]bool{
		"the source's report that the attempt Succeeded":  reported,
		"the target's MigrationTargetReady":               received,
		"the network grant's promotion":                   promotedNet,
		"the volume grant's promotion":                    promotedVol,
		"the volume grant's record of a complete release": released,
	} {
		if !ok {
			t.Errorf("never seen: %s (attempt %s)", what, r.AttemptID)
		}
	}
	if !slices.ContainsFunc(r.Logs["relay target"], func(l string) bool {
		return strings.Contains(l, "claimed") && r.AttemptID != "" && strings.Contains(l, r.AttemptID)
	}) || len(r.Logs["relay source"]) == 0 {
		t.Errorf("no guest memory went through the hosts' relays for attempt %s: source %q, target %q", r.AttemptID, r.Logs["relay source"], r.Logs["relay target"])
	}
	if !slices.ContainsFunc(r.Logs["volumeplugin source"], func(l string) bool {
		return letGoCleanly(l, r.SourceAttachment, r.SourceMapping.ClientAddr)
	}) {
		t.Errorf("the source's volumeplugin did not log that it let go of %s with every write settled:\n%s", r.SourceAttachment, strings.Join(r.Logs["volumeplugin source"], "\n"))
	}
	if !slices.ContainsFunc(r.Logs["volumeprovider"], func(l string) bool {
		return strings.Contains(l, `"msg":"the host let go"`) && strings.Contains(l, r.SourceAttachment) && strings.Contains(l, "FLUSHED")
	}) {
		t.Errorf("the volumeprovider did not log that it took the source's word for %s:\n%s", r.SourceAttachment, strings.Join(r.Logs["volumeprovider"], "\n"))
	}
}

// attemptOfCentral is checkAttempt's part for a move to another cell, which central runs:
// status.migration of the Machine.
func (r *moveRecord) attemptOfCentral(t *testing.T, before, after harness.Machine) {
	t.Helper()
	want := fmt.Sprintf("live: the Machine runs at epoch %d", r.TargetEpoch)
	if c := harness.ConditionOf(after.Status.Conditions, "Migration"); c == nil || c.Message != want {
		t.Errorf("the Migration condition is %+v, want %q", c, want)
	}
	// The attempt has the first epoch above all that the source's cell may use.
	attempt := before.Status.DelegatedUpToEpoch + 1
	for _, e := range r.Events {
		mig := e.Machine
		if mig == nil {
			continue
		}
		if mig.Phase != "" {
			r.phase(mig.Phase)
			if mig.Mode != "Live" || mig.TargetEpoch != attempt || mig.AttemptID == "" || (r.AttemptID != "" && mig.AttemptID != r.AttemptID) {
				t.Errorf("an attempt that is not the one live attempt %s: %+v", r.AttemptID, mig)
			}
			r.AttemptID = mig.AttemptID
		}
		if c := harness.ConditionOf(e.Conditions, "Migration"); c != nil && c.Message == want && r.DurationSeconds == 0 {
			r.DurationSeconds = e.At.Sub(r.RequestedAt).Seconds()
		}
	}
	if !slices.Equal(r.Phases, []string{"Preparing", "Migrating", "SwitchingOver"}) {
		t.Errorf("the attempt's phases were %v", r.Phases)
	}
}

// attemptInCell is checkAttempt's part for a move inside a cell: the cell's record of it,
// status.execution of the assignment's copy there. Central has no attempt.
func (r *moveRecord) attemptInCell(t *testing.T) {
	t.Helper()
	for _, e := range r.Events {
		if e.Machine != nil && e.Machine.Phase != "" {
			t.Errorf("central started an attempt of its own: %+v", e.Machine)
		}
		if e.runs(r.TargetRun) && r.DurationSeconds == 0 {
			r.DurationSeconds = e.At.Sub(r.RequestedAt).Seconds()
		}
		x := e.Execution
		if x == nil || e.At.Before(r.RequestedAt) {
			continue
		}
		if p := x.step(r.TargetRun); p != "" {
			r.phase(p)
		}
		if x.AttemptID != "" {
			if r.AttemptID != "" && x.AttemptID != r.AttemptID {
				t.Errorf("another attempt than %s: %+v", r.AttemptID, x)
			}
			r.AttemptID = x.AttemptID
		}
	}
	if !slices.Equal(r.Phases, []string{cellPreparing, cellMigrating, cellArrived}) {
		t.Errorf("the steps of the cell's record were %v", r.Phases)
	}
}

// phase adds p to r.Phases, if it is not the last one.
func (r *moveRecord) phase(p string) {
	if len(r.Phases) == 0 || r.Phases[len(r.Phases)-1] != p {
		r.Phases = append(r.Phases, p)
	}
}

// moveObject is a Machine, an instance or a grant, as far as moveWatch
// reads it: never a grant's credentials.
type moveObject struct {
	Kind     string       `json:"kind"`
	Metadata harness.Meta `json:"metadata"`
	Spec     struct {
		Role          string                 `json:"role"`
		Epoch         int64                  `json:"epoch"`
		AssignmentRef *harness.AssignmentRef `json:"assignmentRef"`
	} `json:"spec"`
	Status struct {
		State                string              `json:"state"`
		Phase                string              `json:"phase"`
		Host                 string              `json:"host"`
		LiveMigration        bool                `json:"liveMigration"`
		LiveMigrationRefusal string              `json:"liveMigrationRefusal"`
		PromotedEpoch        int64               `json:"promotedEpoch"`
		Conditions           []harness.Condition `json:"conditions"`
		Migration            *moveMigration      `json:"migration"`
		Handover             *volumeHandover     `json:"handover"`
		// Responsible is a Machine's, or an assignment's in its cell, and Execution an
		// assignment's: what the cell runs of it, and its part in a move to another cell.
		Responsible *harness.Responsible `json:"responsible"`
		Execution   *struct {
			Epoch     int64 `json:"epoch"`
			Migration *struct {
				AttemptID   string `json:"attemptID"`
				HandedOff   string `json:"handedOff"` // it holds a token
				RollingBack string `json:"rollingBack"`
			} `json:"migration"`
			Previous *struct {
				Reason string `json:"reason"`
			} `json:"previous"`
			Handover *cellHandover `json:"handover"`
		} `json:"execution"`
		// ExecutionEpoch is a Machine's.
		ExecutionEpoch int64 `json:"executionEpoch"`
	} `json:"status"`
}

// moveMigration is status.migration of a Machine (the attempt) or of an
// instance (its host's report), without the endpoints, which hold a token.
type moveMigration struct {
	Phase           string `json:"phase,omitempty"`
	Mode            string `json:"mode,omitempty"`
	AttemptID       string `json:"attemptID,omitempty"`
	TargetEpoch     int64  `json:"targetEpoch,omitempty"`
	TransferStarted bool   `json:"transferStarted,omitempty"`
	Durable         bool   `json:"durable,omitempty"`
	DurableWrites   bool   `json:"durableWrites,omitempty"`
	Message         string `json:"message,omitempty"`
}

// volumeHandover is status.handover of a target's volume grant: how the source
// ended as the volume's holder (Released or Fenced), and whether its host vouched
// for every write.
type volumeHandover struct {
	Source   string `json:"source"`
	Complete bool   `json:"complete"`
}

// cellHandover is a cell's part in a live move between cells, without the endpoint,
// which holds a token.
type cellHandover struct {
	AttemptID string `json:"attemptID"`
	State     string `json:"state"`
	Message   string `json:"message,omitempty"`
}

// cellExecution is status.execution of an assignment's copy in its cell, as far as it
// shows a live migration inside the cell.
type cellExecution struct {
	Epoch int64
	// AttemptID is of the migration under way, HandedOff whether its source may have
	// been told to send the guest, and RollingBack why it is given up.
	AttemptID   string `json:",omitempty"`
	HandedOff   bool   `json:",omitempty"`
	RollingBack string `json:",omitempty"`
	// Previous is why the run before this one ended.
	Previous string `json:",omitempty"`
}

// The steps of a live migration inside a cell, as its record shows them: the target is
// made; the source may send the guest; the guest left, and the target's epoch is the
// Machine's.
const (
	cellPreparing   = "Preparing"
	cellMigrating   = "Migrating"
	cellArrived     = "Arrived"
	cellRollingBack = "RollingBack"
)

// step is the step of the migration to the epoch run that x shows, or "".
func (x cellExecution) step(run int64) string {
	switch {
	case x.RollingBack != "":
		return cellRollingBack
	case x.HandedOff:
		return cellMigrating
	case x.AttemptID != "":
		return cellPreparing
	case x.Epoch == run && x.Previous == "Migration":
		return cellArrived
	}
	return ""
}

// moveEvent is a state of one object, as a watch in Scope (central or
// a cell) brought it.
type moveEvent struct {
	At            time.Time
	Scope         string
	Kind, Name    string
	CentralUID    string
	Epoch         int64                `json:",omitempty"` // the Machine's
	GrantEpoch    int64                `json:",omitempty"` // a grant's own: a volume counts its own epochs
	State         string               `json:",omitempty"`
	Host          string               `json:",omitempty"`
	PromotedEpoch int64                `json:",omitempty"`
	Handover      *volumeHandover      `json:",omitempty"`
	Role          string               `json:",omitempty"`
	Responsible   *harness.Responsible `json:",omitempty"`
	CellHandover  *cellHandover        `json:",omitempty"`
	// Execution is an assignment's in its cell, and ExecutionEpoch a Machine's.
	Execution      *cellExecution      `json:",omitempty"`
	ExecutionEpoch int64               `json:",omitempty"`
	Deleting       bool                `json:",omitempty"`
	Machine        *moveMigration      `json:",omitempty"`
	Report         *moveMigration      `json:",omitempty"`
	Conditions     []harness.Condition `json:",omitempty"`
}

// runs reports whether e is a cell's instance that runs a Machine at epoch, and Running.
func (e moveEvent) runs(epoch int64) bool {
	return e.Kind == "MachineInstance" && e.Role != "Assignment" && e.Epoch == epoch && e.State == "Running"
}

// moveWatch samples a move from before the request until finish.
type moveWatch struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
	origin time.Time

	disk   *diskWatch
	source []harness.VCPUSample
	target []harness.VCPUSample
	looked []time.Time

	mu     sync.Mutex
	dstUID string
	events []moveEvent
}

// watchMove starts sampling the move of the Machine machineUID, whose
// volume is mapped by oldMap for the grant oldAtt, and whose source instance
// is src:
//   - every 10 ms the vCPU threads' CPU time of both VMMs, and the
//     volume's krbd mappings and the source's device (diskWatch), without a
//     process of its own;
//   - as fast as the CLIs answer, the lock's owners and the watchers;
//   - by watches, the Machine, its instances and grants, in central and in
//     cells.
func watchMove(t *testing.T, machineUID, volume string, src harness.Guest, oldAtt string, cells ...*harness.Cell) *moveWatch {
	t.Helper()
	w := watchGuests(t, vmL, machineUID, src, cells...)
	stop := w.ctx.Done()
	w.disk.volume, w.disk.attachment = volume, oldAtt
	w.disk.start(&w.wg, stop)
	return w
}

// watchGuests is the part of watchMove that costs the host next to nothing,
// of the move of the Machine name: the vCPU samples and the watches.
func watchGuests(t *testing.T, name, machineUID string, src harness.Guest, cells ...*harness.Cell) *moveWatch {
	t.Helper()
	wctx, cancel := context.WithCancel(ctx)
	w := &moveWatch{ctx: wctx, cancel: cancel, origin: time.Now(), disk: &diskWatch{}}
	stop := wctx.Done()
	var srcPID, dstPID int
	var searched time.Time
	loop(&w.wg, stop, 10*time.Millisecond, func() {
		now := time.Now()
		if srcPID == 0 || dstPID == 0 && now.Sub(searched) > 50*time.Millisecond {
			searched = now
			if srcPID == 0 {
				srcPID = harness.FindVMM("/proc", src.ID)
			}
			w.mu.Lock()
			id := w.dstUID
			w.mu.Unlock()
			if id != "" {
				dstPID = harness.FindVMM("/proc", id)
			}
		}
		w.looked = append(w.looked, now)
		if ns, n := harness.VCPUTime("/proc", srcPID); srcPID != 0 && n > 0 {
			w.source = append(w.source, harness.VCPUSample{At: time.Now(), NS: ns})
		}
		if ns, n := harness.VCPUTime("/proc", dstPID); dstPID != 0 && n > 0 {
			w.target = append(w.target, harness.VCPUSample{At: time.Now(), NS: ns})
		}
	})
	for _, cell := range append([]*harness.Cell{central}, cells...) {
		watched := []string{harness.ResMachineInstance, harness.ResNetworkAttachment, harness.ResVolumeAttachment}
		if cell == central {
			watched = append(watched, harness.ResMachine)
		}
		for _, res := range watched {
			args := []string{res}
			if res == harness.ResMachine {
				args = append(args, "--field-selector", "metadata.name="+name)
			} else {
				args = append(args, "-l", machineUIDLabel+"="+machineUID)
			}
			w.wg.Go(func() {
				err := watchObjects(wctx, cell, func(o moveObject) { w.see(cell.String(), src.ID, o) }, args...)
				if wctx.Err() == nil {
					t.Errorf("the watch of %s in %s ended: %v", res, cell, err)
				}
			})
		}
	}
	return w
}

// watchObjects calls see with every state of the tenant's objects that args name for
// kubectl get, in cell c or, when c is nil, in central, until ctx or the watch ends.
func watchObjects[T any](ctx context.Context, c *harness.Cell, see func(T), args ...string) error {
	kubeconfig := env.Kubeconfig()
	if c != nil {
		kubeconfig = env.CellAdminKubeconfig(c)
	}
	cmd := exec.CommandContext(ctx, "kubectl", append([]string{"--kubeconfig", kubeconfig, "-n", ns, "get", "--watch", "-o", "json"}, args...)...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() { _ = cmd.Wait() }()
	for dec := json.NewDecoder(out); ; {
		var o T
		if err := dec.Decode(&o); err != nil {
			return err
		}
		see(o)
	}
}

// see records o.
func (w *moveWatch) see(scope, srcUID string, o moveObject) {
	l := o.Metadata.Labels
	e := moveEvent{At: time.Now(), Scope: scope, Kind: o.Kind, Name: o.Metadata.Name, CentralUID: o.Metadata.UID,
		State: o.Status.State + o.Status.Phase, Host: o.Status.Host, PromotedEpoch: o.Status.PromotedEpoch,
		Handover: o.Status.Handover, Role: o.Spec.Role, Responsible: o.Status.Responsible,
		Deleting: o.Metadata.DeletionTimestamp != "", ExecutionEpoch: o.Status.ExecutionEpoch, Conditions: o.Status.Conditions}
	if uid := l["runtime.ectobase.dev/central-uid"]; uid != "" {
		e.CentralUID = uid
	}
	e.Epoch, _ = strconv.ParseInt(l["runtime.ectobase.dev/epoch"], 10, 64)
	if strings.HasSuffix(o.Kind, "Attachment") {
		e.GrantEpoch = o.Spec.Epoch
	}
	if x := o.Status.Execution; x != nil {
		e.CellHandover = x.Handover
		e.Execution = &cellExecution{Epoch: x.Epoch}
		if m := x.Migration; m != nil {
			e.Execution.AttemptID, e.Execution.HandedOff, e.Execution.RollingBack = m.AttemptID, m.HandedOff != "", m.RollingBack
		}
		if x.Previous != nil {
			e.Execution.Previous = x.Previous.Reason
		}
	}
	if o.Kind == "Machine" {
		e.Machine = o.Status.Migration
		if e.Machine == nil {
			e.Machine = &moveMigration{}
		}
	} else {
		e.Report = o.Status.Migration
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	// Only what a cell made for an assignment runs: not the assignments, and not the
	// place that central holds in the other cell.
	if o.Kind == "MachineInstance" && e.CentralUID != srcUID && o.Spec.AssignmentRef != nil {
		w.dstUID = e.CentralUID
	}
	w.events = append(w.events, e)
}

// finish ends the sampling, once, and puts what it saw into rec.
func (w *moveWatch) finish(rec *moveRecord) {
	w.once.Do(func() {
		w.cancel()
		w.wg.Wait()
		slices.SortStableFunc(w.events, func(a, b moveEvent) int { return a.At.Compare(b.At) })
		rec.Events = w.events
		rec.Mappings, rec.Writable, rec.LockOwners, rec.Watchers = w.disk.mappings, w.disk.clients.Known(w.disk.writable), w.disk.owners, w.disk.watchers
		rec.SourceDevice, rec.Clients = w.disk.device, w.disk.clients
		rec.SourceSamples, rec.TargetSamples = len(w.source), len(w.target)
		rec.SourceRan, rec.TargetRan = harness.Executing(w.source, w.origin), harness.Executing(w.target, w.origin)
		for i := 1; i < len(w.looked); i++ {
			rec.LongestSampleGapSeconds = max(rec.LongestSampleGapSeconds, w.looked[i].Sub(w.looked[i-1]).Seconds())
		}
	})
}

// checkHandover fails unless what was seen of who has the Machine, in central and in each
// cell, is one handover from the cell from to the cell to.
//
// The watches of two APIs do not show which of two things came first (seenAtOnce), but a
// state was never seen before it was there. So what is compared here is only that: cell to
// said that it has the Machine after the source's guest ran last.
func (r *moveRecord) checkHandover(t *testing.T, from, to *harness.Cell) {
	t.Helper()
	// said are the distinct values of what, one after the other, that scope showed.
	said := func(scope *harness.Cell, what func(moveEvent) string) []string {
		var out []string
		for _, e := range r.Events {
			if e.Scope != scope.String() || (e.Kind != "Machine" && e.Role != "Assignment") || (scope == central) != (e.Kind == "Machine") {
				continue
			}
			if v := what(e); v != "" && (len(out) == 0 || out[len(out)-1] != v) {
				out = append(out, v)
			}
		}
		return out
	}
	responsible := func(e moveEvent) string { return e.Responsible.String() }
	part := func(e moveEvent) string {
		if e.CellHandover == nil {
			return ""
		}
		if e.CellHandover.AttemptID != r.AttemptID {
			return "another attempt's " + e.CellHandover.State
		}
		return e.CellHandover.State
	}
	onItsWay := "->" + to.Name
	for _, c := range []struct {
		what      string
		got, want []string
	}{
		{"central said that the Machine's cell is", said(central, responsible), []string{from.Name, onItsWay, to.Name}},
		{from.Name + " said that the Machine's cell is", said(from, responsible), []string{from.Name, onItsWay}},
		{to.Name + " said that the Machine's cell is", said(to, responsible), []string{to.Name}},
		{from.Name + "'s part in the move was", said(from, part), []string{"Sending", "Left"}},
		{to.Name + "'s part in the move was", said(to, part), []string{"Receiving", "TookOver"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s %q, want %q", c.what, c.got, c.want)
		}
	}
	for _, e := range r.Events {
		if e.Scope == to.Name && e.Responsible.String() == to.Name {
			if !e.At.After(r.SourceStoppedAt) {
				t.Errorf("%s said at %v that it has the Machine, and the source's guest ran until %v", to.Name, e.At, r.SourceStoppedAt)
			}
			break
		}
	}
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"bufio"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/bench"
	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testHeldSource is a live migration whose source cannot let go in time: a
// process on its host keeps the volume's device open, so that no Unstage ends.
// The guest is paused meanwhile, so the volumeprovider does not wait for
// longer than its deadline (https://ectobase.dev/operate/certificates/#release-statements): it
// cuts the source's client off. Here an entry on Ceph's blocklist is right, and it is the
// proof of the order. The move is one inside cell-a, for a drain. It runs after
// testLiveMigration, with its VM.
//
// It fails unless
//   - the source's client is on the blocklist, by Ceph's own OSD maps, before
//     the target's mapping takes writes or its vCPUs run, and the image's lock
//     passes from the one to the other; nobody has a Fence;
//   - no write that the disk acknowledged is lost (the journal, as in
//     testLiveMigration), and the guest goes on with its memory if the source's
//     runtime reports durable writes, and else is started anew from the disk
//     (core: the guest's memory may not match its volumes);
//   - the cell gives the source's grant up while the device is still held, and once
//     it is closed the host lets go after all: the instance, the mapping and the
//     grant go;
//   - of all that the provider owes only the block of this client is new, and it
//     stays. The host was cut off already, so nobody waits for its word any more,
//     and nobody passes it on. Block and cephx user end by themselves, about 3 to
//     4 h later, which no run waits for: provider-ceph's VM test shows that (make
//     test-vm-block-ends).
//
// Everything seen is in artifacts/record/live-migration-held-source.json.
func testHeldSource(t *testing.T) {
	m := waitMachine(t, vmL, 10*time.Minute, vmL+" to run on cell-a", running(cellHosts(t, "cell-a")...))
	from := m.Status.Host
	to := otherCellAHost(t, from)
	src := guest(t, vmL)
	var vol harness.Volume
	if err := env.Get(ctx, &vol, "-n", ns, harness.ResVolume, vmL+"-root"); err != nil {
		t.Fatal(err)
	}
	ip, mac := address(t, src)
	boot, hash := bootID(t, src), writeData(t, src)
	oldAtt, oldMap := attachmentOf(t, vmL+"-root", src), onlyMapping(t, vol.Metadata.UID)
	oldGrant := runGrant(t, vmL+"-root", src).Metadata.Name
	owedBefore, err := fenceObligations()
	if err != nil {
		t.Fatal(err)
	}
	startJournal(t, src)

	rec := &heldSourceRecord{moveRecord: moveRecord{From: from, To: to, IP: ip, MAC: mac, BootID: boot, SourceEpoch: m.Status.Epoch, SourceRun: src.Epoch, SourceAttachment: oldAtt, SourceMapping: oldMap}}
	t.Cleanup(func() { record(t, "live-migration-held-source.json", rec) })
	w := watchMove(t, m.Metadata.UID, vol.Metadata.UID, src, oldAtt, harness.CellA)
	t.Cleanup(func() { w.finish(&rec.moveRecord) }) // before the record's cleanup
	letGo := holdDevice(t, from, oldAtt)
	before := osdMapNow(t)
	requested := guestClock(t, src)
	rec.RequestedAt = time.Now()
	undrain := drainHost(t, from)

	eventually(t, 5*time.Minute, "the volumeprovider to cut the held source off", func() (bool, string, error) {
		owed, err := handoverFences(oldAtt)
		rec.Obligations = owed
		return len(owed) > 0, fmt.Sprintf("%+v", owed), err
	})
	grant := fmt.Sprintf("runtime.ectobase.dev/epoch=%d,storage.ectobase.dev/volume-uid=%s", src.Epoch+1, vol.Metadata.UID)
	eventually(t, 2*time.Minute, "the volume to be the target's", func() (bool, string, error) {
		var l harness.List[moveObject]
		if err := env.CellGet(ctx, harness.CellA, &l, "-n", ns, harness.ResVolumeAttachment, "-l", grant); err != nil {
			return false, "", err
		}
		if len(l.Items) == 1 {
			rec.Handover = l.Items[0].Status.Handover
		}
		return rec.Handover != nil, fmt.Sprintf("%d grants", len(l.Items)), nil
	})
	// Only then may the host speak: a word that comes before the provider released the
	// grant would still end the block.
	eventually(t, 2*time.Minute, "the volumeprovider to release the source's grant without its host", func() (bool, string, error) {
		left, err := grantFinalizers(src.Cell, oldGrant)
		return err == nil && !strings.Contains(left, "storage.ectobase.dev/volumeprovider"), left, err
	})
	// Still held: the source's host had no part in all this. Else the scenario
	// proves nothing.
	if ms, err := mappingsOf(vol.Metadata.UID); err != nil || !slices.ContainsFunc(ms, func(m harness.RBDMapping) bool { return m.ClientID == oldMap.ClientID }) {
		t.Fatalf("the source's mapping is gone though its device is held open: %+v (%v)", ms, err)
	}
	letGo()
	rec.DeviceClosedAt = time.Now()

	rec.DurableWrites = w.durableWrites(src.ID)
	wantRun := src.Epoch + 1
	if rec.DurableWrites {
		waitNextRun(t, m, to)
	} else {
		// The guest never ran at that epoch, which ends without the source's host. The
		// cell starts it anew at the next.
		wantRun++
		waitMachine(t, vmL, 15*time.Minute, vmL+" to start anew in cell-a", func(now harness.Machine) (bool, error) {
			ok, _ := running(cellHosts(t, harness.CellA.Name)...)(now)
			return ok && now.Status.ExecutionEpoch >= wantRun, nil
		})
	}
	dst := guest(t, vmL)
	rec.TargetEpoch, rec.TargetRun = machine(t, vmL).Status.Epoch, dst.Epoch
	instanceGone(t, from, src.ID, 5*time.Minute)
	eventually(t, 5*time.Minute, "the source's mapping to go", func() (bool, string, error) {
		ms, err := mappingsOf(vol.Metadata.UID)
		return err == nil && len(ms) == 1 && ms[0].ClientID != oldMap.ClientID, fmt.Sprintf("%+v", ms), err
	})
	eventually(t, 5*time.Minute, "the source's grant to go", func() (bool, string, error) {
		left, err := grantFinalizers(src.Cell, oldGrant)
		return err == nil && left == "", left, err
	})

	// The block stays, and nothing else.
	owed, err := fenceObligations()
	if err != nil {
		t.Fatal(err)
	}
	rec.Obligations = slices.DeleteFunc(owed, func(o harness.FenceObligation) bool {
		return slices.ContainsFunc(owedBefore, func(b harness.FenceObligation) bool { return b.ID == o.ID })
	})
	want := harness.FenceObligation{Volume: vol.Metadata.UID, Holder: "attachment/" + oldAtt, Reason: "LiveHandover", Entry: "addr " + oldMap.BlockEntry()}
	if len(rec.Obligations) == 1 {
		want.ID = rec.Obligations[0].ID
	}
	if !slices.Equal(rec.Obligations, []harness.FenceObligation{want}) {
		t.Errorf("the move left the fence obligations %+v; want the source's only, %+v", rec.Obligations, want)
	}
	rec.Blocklisted = blocklistedSince(t, before)
	i := slices.IndexFunc(rec.Blocklisted, func(c bench.BlocklistedClient) bool { return c.Addr == oldMap.BlockEntry() })
	if i < 0 {
		t.Fatalf("no OSD map since the request blocklists %s: %+v", oldMap.BlockEntry(), rec.Blocklisted)
	}
	entry := rec.Blocklisted[i]
	if len(rec.Blocklisted) != 1 || !entry.Removed.IsZero() {
		t.Errorf("the move blocklisted %+v; want the source's clients only, %s, and still", rec.Blocklisted, oldMap.BlockEntry())
	}
	w.finish(&rec.moveRecord)
	rec.checkCutOff(t, entry.From)
	if rec.DurableWrites {
		rec.checkGuests(t)
		rec.checkJournal(t, rec.endJournal(t, dst, vol.Metadata.UID), requested)
		if entry.From.After(rec.TargetStartedAt) {
			t.Errorf("the target ran at %v, before the first OSD map that blocklists the source's client (%v)", rec.TargetStartedAt, entry.From)
		}
	}

	// The guest, with its memory or without it.
	if rec.Handover == nil || *rec.Handover != (volumeHandover{Source: "Fenced"}) {
		t.Errorf("the target's grant says of the source %+v; want it Fenced, with nobody to vouch for its writes", rec.Handover)
	}
	if id := bootID(t, dst); rec.TargetEpoch != rec.SourceEpoch || rec.TargetRun != wantRun || (id == boot) != rec.DurableWrites {
		t.Errorf("%s runs at epoch %d with the boot id %s (before the move %s); want epoch %d of the assignment %d, and the same boot only with durable writes (%v)", vmL, rec.TargetRun, id, boot, wantRun, rec.SourceEpoch, rec.DurableWrites)
	}
	if gotIP, gotMAC := address(t, dst); gotIP != ip || gotMAC != mac {
		t.Errorf("after the move %s has %s and %s, want %s and %s", vmL, gotIP, gotMAC, ip, mac)
	}
	if got := readData(t, dst); got != hash {
		t.Errorf("after the move %s's data area hashes to %s, want %s", vmL, got, hash)
	}
	if g := writeData(t, dst); g != readData(t, dst) {
		t.Errorf("what %s wrote after the move does not read back", vmL)
	}
	if fs := fencesOf(t, vmL); len(fs) != 0 {
		t.Errorf("the move left the Fences %v; the storage provider cuts a source off by itself", fs)
	}
	undrain()
	rec.Logs = map[string][]string{
		"volumeprovider":      grep(podLog(t, harness.ProvidersNamespace, "volumeprovider", "", rec.RequestedAt), oldAtt, "live migration's source"),
		"volumeplugin source": grep(volumePluginLog(t, from, rec.RequestedAt), oldAtt),
	}
}

// heldSourceRecord is artifacts/record/live-migration-held-source.json.
type heldSourceRecord struct {
	moveRecord
	// Obligations are the volumeprovider's fence obligations that the move left.
	Obligations    []harness.FenceObligation
	DeviceClosedAt time.Time
	// Handover is what the target's grant says of the source; DurableWrites
	// what the source's runtime said of its guest's writes.
	Handover      *volumeHandover
	DurableWrites bool
}

// checkCutOff fails if two clients could have written the volume at any sample.
// The source's mapping stays, but its client can write no more from the first OSD
// map on that has it on the blocklist, made at cutOff: no other writable mapping
// may have been there before.
func (r *heldSourceRecord) checkCutOff(t *testing.T, cutOff time.Time) {
	t.Helper()
	old := r.SourceMapping.ClientID
	for what, s := range map[string]harness.HolderStates{"writable mappings": r.Writable, "lock owners": r.LockOwners} {
		if s.Samples == 0 || len(s.States) < 2 {
			t.Errorf("the volume's %s: %d samples, states %+v (last error: %s); the switch was not seen", what, s.Samples, s.States, s.LastError)
		}
	}
	for _, st := range r.Writable.States {
		others := slices.DeleteFunc(slices.Clone(st.Clients), func(c string) bool { return c == old })
		if len(others) > 1 {
			t.Errorf("two writable mappings besides the source's: %+v; the volume's clients: %v", st, r.Clients)
		}
		if len(others) > 0 && st.First.Before(cutOff) {
			t.Errorf("the target's mapping was writable at %v, the first OSD map that blocklists the source's client %s is of %v", st.First, r.SourceMapping.ClientAddr, cutOff)
			break
		}
	}
	moved := false
	for _, st := range r.LockOwners.States {
		if len(st.Clients) > 1 {
			t.Errorf("the volume had %d lock owners at once: %+v", len(st.Clients), st)
		}
		if slices.Contains(st.Clients, old) && moved {
			t.Errorf("the source owned the lock again after another client: %+v", st)
		}
		moved = moved || (len(st.Clients) > 0 && !slices.Contains(st.Clients, old))
	}
	if !moved {
		t.Errorf("no client but the source's %s was ever seen to own the lock: %+v", old, r.LockOwners.States)
	}
}

// grantFinalizers are the name and the finalizers of VolumeAttachment name in cell c, ""
// once it is gone. The volumeprovider's goes as it releases the grant, the computelet's as
// the host lets go.
func grantFinalizers(c *harness.Cell, name string) (string, error) {
	out, err := env.RuntimeKubectl(ctx, c, "-n", ns, "get", harness.ResVolumeAttachment, name, "--ignore-not-found", "-o", "jsonpath={.metadata.name} {.metadata.finalizers}")
	return strings.TrimSpace(out), err
}

// durableWrites reports whether the runtime of the source instance uid said that
// every write its guest was told is done is at the storage.
func (w *moveWatch) durableWrites(uid string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(w.events, func(e moveEvent) bool {
		return e.Kind == "MachineInstance" && e.CentralUID == uid && e.Report != nil && e.Report.DurableWrites
	})
}

// holdDevice keeps attachment att's device on node open, without reading or
// writing it, until the function it returns is called. The device is the
// attachment's by its name and its UUID, which node is checked for first.
func holdDevice(t *testing.T, node, att string) (letGo func()) {
	t.Helper()
	devs, err := harness.ListDMDevices("/sys")
	if err != nil || !slices.ContainsFunc(devs, func(d harness.DMDevice) bool { return d.Attachment == att }) {
		t.Fatalf("no device of the attachment %s: %+v (%v)", att, devs, err)
	}
	// The process ends with its standard input, also when this one dies.
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", node, "sh", "-ec", `exec 3<"/dev/mapper/ectobase-$0"; echo held; cat >/dev/null`, att)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	letGo = sync.OnceFunc(func() {
		_ = in.Close()
		_ = cmd.Wait()
	})
	t.Cleanup(letGo)
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "held\n" {
		letGo()
		t.Fatalf("holding the device of %s on %s open: %q %v %s", att, node, line, err, stderr.String())
	}
	return letGo
}

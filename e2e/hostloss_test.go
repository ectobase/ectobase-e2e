// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testHostLoss (spec §4.4, revised by D13): vm-a's host loses its cell's
// API (the partition is verified to cut it and only it) while its VM, krbd
// and VXLAN traffic go on. The hostwatch marks the Host Lost; a HostLost
// Fence with the host's address is enforced by evpn and ceph; vm-a recovers
// on vm-b's host at a new epoch with its IP and disk. The leftover VM on the
// lost host still runs (spec §4.4, §7 D13/D20):
//   - Its round trip to vm-b fails: its ping gets no answer (the address
//     fence withdrew its routes, and vm-a's address and MAC answer on the
//     recovered side).
//   - It cannot write the disk (krbd blocklist): its O_DIRECT, fsync'd
//     write fails or hangs (D20), never succeeds, and never shows on the
//     recovered side.
//
// A known Stage 0 gap is recorded, not failed: evpn's address fence only
// withdraws routes and does not drop the fenced host's traffic, so vm-b
// still receives the leftover's echo requests (to a static ARP entry).
// artifacts/record/host-loss.json records it, so that the gap is stated
// rather than exclusion inferred from a failed round trip (cell spec §5,
// "no inferred exclusion"). evpn ingress filtering is a provider
// follow-up. Once the partition heals, a cell admin returns the host (returnHost:
// the declaration ended its computelet's session), and its computelet removes
// the leftover.
func testHostLoss(t *testing.T) {
	a, b := machine(t, vmA), machine(t, vmB)
	lost, peer := a.Status.Host, b.Status.Host
	s.lostHost = lost
	if lost == peer {
		t.Fatalf("vm-a and vm-b share %s; the offline migration keeps them apart", lost)
	}
	old := guest(t, vmA)
	oldAtt := readyGrant(t, vmA+"-root")
	gB := guest(t, vmB)
	s.dataHash = writeData(t, old)

	heal := partition(t, lost)
	partitionCutsOnlyTheCell(t, lost)
	eventually(t, 5*time.Minute, "the Host "+lost+" to be Lost", func() (bool, string, error) {
		var h harness.Host
		if err := env.CellGet(ctx, harness.CellA, &h, harness.ResHost, lost); err != nil {
			return false, "", err
		}
		return harness.IsTrue(h.Status.Conditions, "Lost"), fmt.Sprintf("%+v", h.Status.Conditions), nil
	})
	waitFence(t, fmt.Sprintf("%s.e%d", vmA, a.Status.Epoch), "HostLost", env.NodeIPs[lost])
	waitRecovered(t, vmA, a.Status.Epoch, peer)
	g := guest(t, vmA)
	if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
		t.Errorf("after the recovery vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the recovery vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	ping(t, gB, s.ipA)

	// The leftover: alive, its round trip to vm-b failing, unable to write
	// the disk. The record is written however the checks end.
	rec := &hostLossRecord{Lost: lost, Peer: peer, Fence: fmt.Sprintf("%s.e%d", vmA, a.Status.Epoch), LeftoverPingRC: -1, LeftoverEchosReachedPeer: -1}
	t.Cleanup(func() { record(t, "host-loss.json", rec) })
	run(t, old, "echo alive", time.Minute)
	leftoverReachesVMB(t, old, g, gB, lost, rec)
	leftoverWrite(t, old, g, lost, rec)

	heal()
	eventually(t, time.Minute, lost+" to reach its cell-apiserver again", func() (bool, string, error) {
		out, err := cellLivez(lost)
		return err == nil, out, err
	})
	returnHost(t, lost)
	instanceGone(t, lost, old.ID, 10*time.Minute)
	waitMappings(t, 2)
	fencesAfterReturn(t, lost, oldAtt, rec)
}

// fencesAfterReturn records which of the lost host's fence obligations are left
// once the host is back and let go of the volume. The entry on the host's
// address stays until an operator releases it. The one on the attachment's
// client may go on the host's signed statement (provider-ceph
// docs/operations.md, "How a holder ends"), if core still carries it to the
// provider: it is recorded, not checked.
func fencesAfterReturn(t *testing.T, lost, att string, rec *hostLossRecord) {
	t.Helper()
	out, err := env.FenceCLI(ctx, "list")
	if err != nil {
		t.Fatalf("listing the fence obligations: %v\n%s", err, out)
	}
	_, all, err := harness.ParseFenceList(out)
	if err != nil {
		t.Fatal(err)
	}
	rec.HostObligations = harness.HostObligations(all, env.NodeIPs[lost], "HostLost")
	rec.AttachmentObligations = slices.DeleteFunc(all, func(o harness.FenceObligation) bool { return o.Holder != "attachment/"+att })
	t.Logf("after %s is back: its address owes %+v, the old attachment %+v", lost, rec.HostObligations, rec.AttachmentObligations)
	if len(rec.HostObligations) == 0 {
		t.Errorf("no HostLost obligation of host/%s is left, and nobody released it:\n%s", env.NodeIPs[lost], out)
	}
}

// partition cuts node off its cell's API and nothing else: iptables in
// the node's network namespace drops what goes to its cell-apiserver's
// endpoint (the NodePort of cell.server on the infra node) and what comes
// back from it. The infra node also runs central, the evpn reflector and
// the other cell's cell-apiserver, and the control plane the node's
// kubelet talks to: all of them stay reachable (partitionCutsOnlyTheCell).
// Its computelet can neither heartbeat nor read; its VMs, krbd and VXLAN
// traffic and its BGP session go on. heal undoes it; it also runs when
// the test ends. The rules are tagged with harness.SuiteRuleTag, so that
// Down deletes them when the process dies before heal.
func partition(t *testing.T, node string) (heal func()) {
	t.Helper()
	rules := partitionRules(env.NodeIPs[harness.InfraNode], cellOf(t, node).NodePort)
	iptables := func(op string, r []string) error {
		args := append(append([]string{"exec", node, "iptables", op}, r...),
			"-m", "comment", "--comment", harness.SuiteRuleTag+"-partition", "-j", "DROP")
		_, err := harness.Run(ctx, "docker", args...)
		return err
	}
	var inserted [][]string
	heal = func() {
		for _, r := range inserted {
			if err := iptables("-D", r); err != nil {
				t.Errorf("healing the partition of %s: %v", node, err)
			}
		}
		inserted = nil
	}
	t.Cleanup(heal)
	for _, r := range rules {
		if err := iptables("-I", r); err != nil {
			t.Fatal(err)
		}
		inserted = append(inserted, r)
	}
	return heal
}

// partitionRules are the chain and match of each rule that cuts a host
// off the cell-apiserver at ip:port: TCP to it, and TCP from it.
func partitionRules(ip string, port int) [][]string {
	p := strconv.Itoa(port)
	return [][]string{
		{"OUTPUT", "-d", ip, "-p", "tcp", "--dport", p},
		{"INPUT", "-s", ip, "-p", "tcp", "--sport", p},
	}
}

// curlTimeout is curl's exit status when --max-time passed: nothing
// answered, not even a refusal.
const curlTimeout = 28

// livez asks for /livez at server, anonymously, from node's network
// namespace (the computelet's: it is hostNetwork). Any answer is a success, also
// an HTTP error: a server that says it is not healthy (its etcd is slow, say) is
// reachable, and that is all a partition decides.
func livez(node, server string) (string, error) {
	return harness.Run(ctx, "docker", "exec", node, "curl", "-ksS", "--max-time", "5", server+"/livez")
}

// cellLivez is the anonymous /livez of node's cell-apiserver, fetched from
// node's network namespace at the endpoint the computelet uses
// (cell.server).
func cellLivez(node string) (string, error) {
	return livez(node, env.CellServer(harness.CellOf(node)))
}

// partitionCutsOnlyTheCell verifies both sides of node's partition (cell-
// apiserver spec §8.3), from node's network namespace: its cell's API
// endpoint does not answer at all (the computelet can neither heartbeat
// nor read), while the other cell's cell-apiserver on the same infra node
// and address, central's kube-apiserver on the control plane and the Ceph
// monitor stay reachable.
func partitionCutsOnlyTheCell(t *testing.T, node string) {
	t.Helper()
	own := cellOf(t, node)
	out, err := cellLivez(node)
	if err == nil {
		t.Fatalf("the partitioned host %s still reaches its cell-apiserver at %s: %s", node, env.CellServer(own), out)
	}
	if code := harness.ExitCode(err); code != curlTimeout {
		t.Fatalf("the partitioned host %s's request to its cell-apiserver failed with curl exit %d, want a timeout (%d): %v", node, code, curlTimeout, err)
	}
	reached := []string{}
	for _, c := range harness.Cells {
		if c == own {
			continue
		}
		if out, err := livez(node, env.CellServer(c)); err != nil {
			t.Fatalf("the partition of %s cut %s's cell-apiserver %s, not only its own: %v\n%s", node, c.Name, env.CellServer(c), err, out)
		}
		reached = append(reached, c.Name+"'s cell-apiserver "+env.CellServer(c))
	}
	centralAPI := "https://" + net.JoinHostPort(env.NodeIPs[harness.ControlPlane], harness.CentralPort)
	if out, err := livez(node, centralAPI); err != nil {
		t.Fatalf("the partition of %s cut central (%s), not only the cell API: %v\n%s", node, centralAPI, err, out)
	}
	reached = append(reached, "central "+centralAPI)
	for _, tcp := range []struct{ what, ip, port string }{
		{"the Ceph monitor", env.CephIP, cephMonitorPort},
	} {
		addr := net.JoinHostPort(tcp.ip, tcp.port)
		if out, err := harness.Run(ctx, "docker", "exec", node, "timeout", "5", "bash", "-c", "exec 3<>/dev/tcp/"+tcp.ip+"/"+tcp.port); err != nil {
			t.Fatalf("the partition of %s cut %s %s, not only the cell API: %v\n%s", node, tcp.what, addr, err, out)
		}
		reached = append(reached, tcp.what+" "+addr)
	}
	t.Logf("the partition of %s cuts its cell-apiserver %s (curl timed out); %s answer", node, env.CellServer(own), strings.Join(reached, ", "))
}

// cephMonitorPort is the Ceph monitor's msgr2 port.
const cephMonitorPort = "3300"

// waitFence waits until the Fence name has reason and ip among its host
// addresses, names both providers as enforcers (the network plugin
// evpn.ectobase.dev and the VolumePool's volumeprovider), and is Complete with both Enforced.
func waitFence(t *testing.T, name, reason, ip string) {
	t.Helper()
	eventually(t, 10*time.Minute, fmt.Sprintf("the Fence %s (%s, %s) to be enforced", name, reason, ip), func() (bool, string, error) {
		var f harness.Fence
		if err := env.Get(ctx, &f, "-n", ns, harness.ResFence, name); err != nil {
			return false, "", err
		}
		ok := f.Spec.Reason == reason && slices.Contains(f.Spec.HostAddresses, ip) &&
			slices.Contains(f.Spec.Enforcers, harness.NetworkPlugin) && slices.Contains(f.Spec.Enforcers, "volumepool/"+harness.VolumePool) &&
			f.Enforced() && harness.IsTrue(f.Status.Conditions, "Complete")
		return ok, fmt.Sprintf("spec %+v status %+v", f.Spec, f.Status), nil
	})
}

// hostLossRecord is artifacts/record/host-loss.json: what the fenced
// leftover could still do. -1 is a value not measured (a check ended
// before it).
type hostLossRecord struct {
	Lost  string `json:"lost"`
	Peer  string `json:"peer"`
	Fence string `json:"fence"`
	// PeerMAC is the MAC of vm-b's static ARP entry on the leftover.
	PeerMAC string `json:"peerMAC"`
	// LeftoverPingRC is the exit status of the leftover's ping to vm-b; it
	// must not be 0.
	LeftoverPingRC int `json:"leftoverPingRC"`
	// LeftoverEchosReachedPeer is how many of the leftover's 5 echo
	// requests vm-b received (its Icmp InEchos delta): the known gap.
	LeftoverEchosReachedPeer int64 `json:"leftoverEchosReachedPeer"`
	// LeftoverWriteOutcome is the leftover's "dd rc=…" line, or "hang".
	LeftoverWriteOutcome string `json:"leftoverWriteOutcome"`
	LeftoverWriteHung    bool   `json:"leftoverWriteHung"`
	LeftoverWriteOutput  string `json:"leftoverWriteOutput"`
	// NonceOnRecovered is whether the recovered vm-a read the leftover's
	// write; it must be false.
	NonceOnRecovered bool `json:"nonceOnRecovered"`
	// HostObligations and AttachmentObligations are the storage provider's
	// fence obligations that are left once the host is back and let go: of its
	// address, and of the old attachment's client.
	HostObligations       []harness.FenceObligation `json:"hostObligations"`
	AttachmentObligations []harness.FenceObligation `json:"attachmentObligations"`
	Note                  string                    `json:"note"`
}

// leftoverReachesVMB checks the leftover's round trip to vm-b: the
// leftover old, given a static ARP entry for vm-b (the MAC the recovered
// vm-a g resolves it to), pings vm-b and must get no answer. How many of
// its echo requests vm-b (gB) received is recorded, not checked: the
// known gap of evpn's address fence.
func leftoverReachesVMB(t *testing.T, old, g, gB harness.Guest, lost string, rec *hostLossRecord) {
	t.Helper()
	var mac string
	eventually(t, 2*time.Minute, "the recovered vm-a's neighbour entry for "+s.ipB, func() (bool, string, error) {
		out, _, err := env.Console(ctx, g, "ping -c 2 -w 5 "+s.ipB+" >/dev/null; ip neigh show dev eth0", time.Minute)
		if err != nil {
			return false, "", err
		}
		mac = neighbourMAC(out, s.ipB)
		return mac != "", out, nil
	})
	rec.PeerMAC = mac
	run(t, old, fmt.Sprintf("arp -i eth0 -s %s %s && ip neigh show dev eth0", s.ipB, mac), time.Minute)
	before := icmpInEchos(t, gB)
	out, rc := runRC(t, old, "ping -c 5 -w 10 "+s.ipB, time.Minute)
	rec.LeftoverPingRC = rc
	after := icmpInEchos(t, gB)
	rec.LeftoverEchosReachedPeer = after - before
	t.Logf("the fenced leftover's pings to vm-b (%s at %s): exit %d, vm-b's Icmp InEchos %d -> %d (delta %d)", s.ipB, mac, rc, before, after, after-before)
	if after != before {
		rec.Note = "known gap: the evpn address fence withdraws the fenced host's routes but does not drop its traffic"
		t.Logf("known gap: the evpn address fence does not drop the fenced host's traffic; vm-b received %d echo requests", after-before)
	}
	if rc == 0 {
		t.Errorf("the fenced leftover on %s still reaches vm-b:\n%s", lost, out)
	}
}

// neighbourMAC is ip's MAC in `ip neigh show dev …` output, or "".
func neighbourMAC(out, ip string) string {
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != ip {
			continue
		}
		if i := slices.Index(f, "lladdr"); i >= 0 && i+1 < len(f) {
			return f[i+1]
		}
	}
	return ""
}

// icmpInEchos is g's count of received ICMP echo requests (/proc/net/snmp).
func icmpInEchos(t *testing.T, g harness.Guest) int64 {
	t.Helper()
	out := run(t, g, "grep '^Icmp:' /proc/net/snmp", time.Minute)
	n, ok := snmpField(out, "Icmp:", "InEchos")
	if !ok {
		t.Fatalf("no Icmp InEchos in %s's /proc/net/snmp: %q", g.ID, out)
	}
	return n
}

// snmpField reads field of the /proc/net/snmp section prefix: a header
// line of names followed by a line of values.
func snmpField(out, prefix, field string) (int64, bool) {
	var rows [][]string
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) > 0 && f[0] == prefix {
			rows = append(rows, f)
		}
	}
	if len(rows) != 2 || len(rows[0]) != len(rows[1]) {
		return 0, false
	}
	i := slices.Index(rows[0], field)
	if i < 1 {
		return 0, false
	}
	n, err := strconv.ParseInt(rows[1][i], 10, 64)
	return n, err == nil
}

// leftoverWrite checks the disk fence: the leftover old writes a nonce to
// its boot disk with O_DIRECT and fsync, so that the write must reach the
// krbd device rather than a host cache. Its dd may fail or hang (D20),
// but must not succeed, and the recovered vm-a g must not read the nonce.
func leftoverWrite(t *testing.T, old, g harness.Guest, lost string, rec *hostLossRecord) {
	t.Helper()
	nonce := strconv.FormatInt(time.Now().UnixNano(), 36)
	run(t, old, fmt.Sprintf(`(printf '%%-511s\n' LEFTOVER-%s | timeout -s KILL 60 dd of=/dev/vda bs=512 seek=196608 count=1 oflag=direct conv=notrunc,fsync; echo "dd rc=$?") >/tmp/leftover.out 2>&1 &`, nonce), time.Minute)
	var leftover string
	rc := ""
	for deadline := time.Now().Add(90 * time.Second); rc == "" && time.Now().Before(deadline); {
		time.Sleep(5 * time.Second)
		leftover, _ = runRC(t, old, "cat /tmp/leftover.out", time.Minute)
		for line := range strings.Lines(leftover) {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "dd rc="); ok {
				rc = v
			}
		}
	}
	rec.LeftoverWriteOutput = leftover
	if rc == "" {
		rec.LeftoverWriteOutcome, rec.LeftoverWriteHung = "hang", true
		t.Logf("the fenced leftover's write: it hangs after 90 s: %q", leftover)
	} else {
		rec.LeftoverWriteOutcome = "dd rc=" + rc
		t.Logf("the fenced leftover's write: dd rc=%s: %q", rc, leftover)
	}
	if rc == "0" {
		t.Errorf("the fenced leftover on %s wrote and synced vm-a's disk (dd rc=0): %q", lost, leftover)
	}
	got := run(t, g, "dd if=/dev/vda bs=512 skip=196608 count=1 iflag=direct 2>/dev/null | head -c 64; echo", time.Minute)
	if rec.NonceOnRecovered = strings.Contains(got, "LEFTOVER-"+nonce); rec.NonceOnRecovered {
		t.Fatalf("the fenced leftover on %s wrote vm-a's disk: %q", lost, got)
	}
}

// hostLeaseNamespace holds the hosts' Leases in a cell (the computelets'
// --lease-namespace); lostMarker is the hostwatch's decision on a Lease
// (core runtimev1alpha1.AnnotationLost).
const (
	hostLeaseNamespace = "ectobase-system"
	lostMarker         = "runtime.ectobase.dev/lost"
)

// returnHost puts the Lost host back in service as a cell admin does
// (core docs/deployment.md, "the same incarnation back in service"): the
// declaration ended its computelet's session, and the cell refuses every
// renewal while the Lease carries the lost marker. It removes the marker,
// restarts the computelet (sparing it its crash-loop back-off), waits
// until the computelet renews the Lease again, then clears Lost on the
// Host. The host keeps its lost-host quarantine (lostAt plus the cell's
// lostHostQuarantine): it takes no new work for the rest of the run.
func returnHost(t *testing.T, host string) {
	t.Helper()
	c := cellOf(t, host)
	var before harness.Lease
	if err := env.CellGet(ctx, c, &before, "-n", hostLeaseNamespace, harness.ResLease, host); err != nil {
		t.Fatal(err)
	}
	if before.Metadata.Annotations[lostMarker] == "" {
		t.Fatalf("the Lost host %s's Lease carries no %s marker: %v", host, lostMarker, before.Metadata.Annotations)
	}
	if out, err := env.CellKubectl(ctx, c, "-n", hostLeaseNamespace, "annotate", harness.ResLease, host, lostMarker+"-"); err != nil {
		t.Fatalf("removing %s's lost marker: %v\n%s", host, err, out)
	}
	kubectl(t, "-n", c.Namespace, "delete", "pod", "-l", computeletPods, "--field-selector", "spec.nodeName="+host, "--wait=false")
	eventually(t, 5*time.Minute, host+"'s computelet to renew its Lease again", func() (bool, string, error) {
		var l harness.Lease
		if err := env.CellGet(ctx, c, &l, "-n", hostLeaseNamespace, harness.ResLease, host); err != nil {
			return false, "", err
		}
		return l.Spec.RenewTime != before.Spec.RenewTime && l.Metadata.Annotations[lostMarker] == "",
			fmt.Sprintf("renewTime %s (before %s), marker %q", l.Spec.RenewTime, before.Spec.RenewTime, l.Metadata.Annotations[lostMarker]), nil
	})
	clear := fmt.Sprintf(`apiVersion: runtime.ectobase.dev/v1alpha1
kind: Host
metadata:
  name: %s
status:
  conditions:
    - type: Lost
      status: "False"
      reason: Returned
      message: the partition healed; back in service (e2e HostLoss)
      lastTransitionTime: %q
`, host, time.Now().UTC().Format(time.RFC3339))
	apply := harness.Cmd{Name: "kubectl", Args: []string{"--kubeconfig", env.CellAdminKubeconfig(c),
		"apply", "--server-side", "--force-conflicts", "--field-manager=e2e-operator", "--subresource=status", "-f", "-"},
		Stdin: strings.NewReader(clear)}
	if out, err := apply.Run(ctx); err != nil {
		t.Fatalf("clearing Lost on %s: %v\n%s", host, err, out)
	}
	eventually(t, 5*time.Minute, "the Host "+host+" back: Ready and not Lost", func() (bool, string, error) {
		var h harness.Host
		if err := env.CellGet(ctx, c, &h, harness.ResHost, host); err != nil {
			return false, "", err
		}
		return harness.IsTrue(h.Status.Conditions, "Ready") && !harness.IsTrue(h.Status.Conditions, "Lost"), fmt.Sprintf("%+v", h.Status.Conditions), nil
	})
}

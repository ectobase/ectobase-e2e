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
	// second is the interface that testLiveInterface gives to vm-l and takes from it, on lan.
	second = "net1"
	// lanPeer is a VM on lan alone, on cell-b.
	lanPeer = "vm-lan"
	// ejectTime is how long the network of an interface that was taken away waits for the
	// guest to let go of the card (core's computelet).
	ejectTime = 10 * time.Second
)

// testLiveInterface: an interface comes to vm-l while it runs, and is taken away twice, once
// from a guest that lets go of the card and once from one that does not.
//
//   - Added: the guest gets the card while it runs, and reaches another VM over it. Nothing is
//     in the way of a live move. Its host is drained, and the VM moves live with both cards.
//   - Taken away: the card leaves the guest, and then the address is free. The VM and its first
//     interface go on.
//   - Added again, which is another attachment of that name. Central moves the VM offline, and it
//     has both cards.
//   - Taken away from a guest that keeps the card: after about ten seconds the network of the
//     card is cut and the address is free all the same. The VM runs on, also when the guest
//     sends through the dead card, and the Machine says that it cannot move live. Switched off
//     and on it starts again at the same epoch, without the card.
//   - Nothing is fenced.
//
// It leaves vm-l in cell-a with its first interface, as it was, but started anew.
func testLiveInterface(t *testing.T) {
	apply(t, networkYAMLOf(lan, "10.21.0.0/24")+"---\n"+volumeYAML(lanPeer))
	waitVolume(t, lanPeer+"-root")
	apply(t, machineManifest(lanPeer, harness.CellB.Name, nic{harness.NetworkClass, lanRef}))
	waitMachine(t, lanPeer, 10*time.Minute, lanPeer+" to run", running(cellHosts(t, harness.CellB.Name)...))
	peer := guest(t, lanPeer)
	ipLAN, _ := address(t, peer)
	ipP, _ := address(t, guest(t, vmP))

	m := waitMachine(t, vmL, 10*time.Minute, vmL+" to run on cell-a", running(cellHosts(t, harness.CellA.Name)...))
	g, start := guest(t, vmL), fencedNow(t)
	uid, boot := m.Metadata.UID, bootID(t, g)
	first := leaseOf(t, uid).Spec
	saysLiveMigratable(t, vmL, "")

	// hasBoth fails unless g has both cards and reaches a VM over each, and nothing is in the way
	// of a live move.
	hasBoth := func() (ip string) {
		t.Helper()
		l := waitLeaseOfInterface(t, uid, second).Spec
		waitCards(t, g, first.MAC, l.MAC)
		configureCards(t, g, map[string]string{first.MAC: first.IP, l.MAC: l.IP})
		ping(t, g, ipP)
		ping(t, g, ipLAN)
		ping(t, peer, l.IP)
		saysLiveMigratable(t, vmL, "")
		return l.IP
	}

	// Added while it runs.
	since := time.Now()
	setInterfaces(t, vmL, true)
	waitCards(t, g, first.MAC, waitLeaseOfInterface(t, uid, second).Spec.MAC)
	cardCame := time.Since(since)
	ip := hasBoth()
	sameRun(t, g, m, boot, start, "with the new interface")

	// It moves live with both.
	from, to := m.Status.Host, otherCellAHost(t, m.Status.Host)
	undrain := drainHost(t, from)
	old := g
	m = waitNextRun(t, m, to)
	instanceGone(t, from, old.ID, 5*time.Minute)
	hostIsEmpty(t, from)
	undrain()
	g = guest(t, vmL)
	if now := hasBoth(); now != ip {
		t.Errorf("after the live move %s has the address %s, and had %s", second, now, ip)
	}
	sameRun(t, g, m, boot, start, "after the live move")

	// Taken away, and the guest lets go.
	before := len(taps(t, g.Node))
	since = time.Now()
	setInterfaces(t, vmL, false)
	waitCards(t, g, first.MAC)
	cardLeft := time.Since(since)
	waitTaps(t, g.Node, before-1)
	interfaceFree(t, g.Cell, uid, second)
	saysLiveMigratable(t, vmL, "")
	sameRun(t, g, m, boot, start, "without the interface")
	ping(t, g, ipP)
	noAnswer(t, peer, ip)

	// Once more. Central moves the VM offline this time.
	setInterfaces(t, vmL, true)
	hasBoth()
	old = g
	m = moveWithin(t, vmL)
	instanceGone(t, old.Node, old.ID, 5*time.Minute)
	g = guest(t, vmL)
	was := boot
	if boot = bootID(t, g); boot == was {
		t.Fatalf("after the offline move %s has the boot id %s as before", vmL, boot)
	}
	ip = hasBoth()

	// The guest keeps the card.
	macs := []string{first.MAC, leaseOfInterface(t, uid, second).Spec.MAC}
	before = len(taps(t, g.Node))
	run(t, g, deafGuest, time.Minute)
	since = time.Now()
	setInterfaces(t, vmL, false)
	waitTaps(t, g.Node, before-1)
	cut := time.Since(since)
	// The time of a deletion has whole seconds.
	if cut < ejectTime-2*time.Second || cut > time.Minute {
		t.Errorf("the network of the card was cut %.1f s after the interface was taken away, want about %s", cut.Seconds(), ejectTime)
	}
	interfaceFree(t, g.Cell, uid, second)
	waitCards(t, g, macs...)
	noAnswer(t, g, ipLAN) // it sends through the card whose device is gone
	noAnswer(t, peer, ip)
	saysLiveMigratable(t, vmL, second)
	time.Sleep(20 * time.Second) // the host asks for the card once more
	waitCards(t, g, macs...)
	ping(t, g, ipP)
	sameRun(t, g, m, boot, start, "while the guest keeps the card")
	if ok, _ := running(g.Node)(machine(t, vmL)); !ok {
		t.Errorf("while the guest keeps the card: %s", statusOf(machine(t, vmL)))
	}

	// The guest does not hear the power button either, so it is stopped hard, after a minute.
	setPower(t, vmL, "Off")
	waitMachine(t, vmL, 5*time.Minute, vmL+" to stop", func(m harness.Machine) (bool, error) { return m.Status.State == "Stopped", nil })
	setPower(t, vmL, "On")
	waitMachine(t, vmL, 5*time.Minute, vmL+" to run again on "+g.Node, running(g.Node))
	g = guest(t, vmL)
	if id := bootID(t, g); id == boot {
		t.Errorf("%s has the boot id %s as before it was switched off", vmL, id)
	} else {
		boot = id
	}
	waitCards(t, g, first.MAC)
	if ip, mac := address(t, g); ip != first.IP || mac != first.MAC {
		t.Errorf("after the power cycle %s has %s and %s, want %s and %s", vmL, ip, mac, first.IP, first.MAC)
	}
	ping(t, g, ipP)
	saysLiveMigratable(t, vmL, "")
	sameRun(t, g, m, boot, start, "after the power cycle")

	deleteMachines(t, lanPeer)
	deleteVolume(t, lanPeer+"-root")
	kubectl(t, "-n", ns, "delete", harness.ResNetwork, lan, "--timeout=5m")
	record(t, "live-interface.json", map[string]any{"cardCameSeconds": cardCame.Seconds(), "cardLeftSeconds": cardLeft.Seconds(), "cutSeconds": cut.Seconds()})
}

// setInterfaces gives the Machine name its first interface, and with both the second one on lan.
func setInterfaces(t *testing.T, name string, both bool) {
	t.Helper()
	on := func(name, network string) map[string]any {
		return map[string]any{"name": name, "attachment": map[string]any{"className": harness.NetworkClass,
			"ref": map[string]any{"apiGroup": "evpn.ectobase.dev", "kind": "Network", "name": network}}}
	}
	list := []map[string]any{on(iface, network)}
	if both {
		list = append(list, on(second, lan))
	}
	patch(t, name, map[string]any{"spec": map[string]any{"interfaces": list}})
}

// saysLiveMigratable waits until the Machine name says that it cannot move live because of
// the interface iface, or, with "", that nothing is in the way.
func saysLiveMigratable(t *testing.T, name, iface string) {
	t.Helper()
	what := name + " to say that nothing is in the way of a live move"
	if iface != "" {
		what = fmt.Sprintf("%s to say that it cannot move live because of %s", name, iface)
	}
	waitMachine(t, name, 3*time.Minute, what, func(m harness.Machine) (bool, error) {
		c := harness.ConditionOf(m.Status.Conditions, "LiveMigratable") // there while it is False
		if iface == "" {
			return c == nil, nil
		}
		return c != nil && c.Status == "False" && strings.Contains(c.Message, "the target would not have the interfaces of the guest") &&
			strings.Contains(c.Message, "interface "+iface), nil
	})
}

// cardsOf are the names of g's network cards by their MAC addresses.
func cardsOf(g harness.Guest) (map[string]string, string, error) {
	out, rc, err := env.Console(ctx, g, `for d in /sys/class/net/eth*; do echo "${d##*/} $(cat "$d/address")"; done`, time.Minute)
	if err == nil && rc != 0 {
		err = fmt.Errorf("listing the network cards of %s exited %d", g.ID, rc)
	}
	cards := map[string]string{}
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) == 2 && strings.HasPrefix(f[0], "eth") && strings.Count(f[1], ":") == 5 {
			cards[f[1]] = f[0]
		}
	}
	return cards, out, err
}

// waitCards waits until g has the network cards with macs, and no other.
func waitCards(t *testing.T, g harness.Guest, macs ...string) {
	t.Helper()
	eventually(t, 2*time.Minute, fmt.Sprintf("the network cards of %s to be %v", g.ID, macs), func() (bool, string, error) {
		cards, state, err := cardsOf(g)
		ok := len(cards) == len(macs)
		for _, mac := range macs {
			ok = ok && cards[mac] != ""
		}
		return ok, state, err
	})
}

// configureCards asks for the address of each card that has none yet, and fails unless the
// cards then have the addresses of want, by their MAC addresses. The guest does it by itself
// for eth0 only, which is whichever card the runtime made first.
func configureCards(t *testing.T, g harness.Guest, want map[string]string) {
	t.Helper()
	address(t, g)
	cards, state, err := cardsOf(g)
	if err != nil {
		t.Fatalf("the network cards of %s: %v\n%s", g.ID, err, state)
	}
	for mac, ip := range want {
		dev := cards[mac]
		if dev == "" {
			t.Fatalf("%s has no network card %s: %v", g.ID, mac, cards)
		}
		if dev != "eth0" {
			run(t, g, fmt.Sprintf("ip link set %s up && udhcpc -i %[1]s -s /e2e-dhcp -n -q -t 10 -T 2 >/tmp/udhcpc1.log 2>&1", dev), 2*time.Minute)
		}
		got, _, ok := harness.GuestAddress(run(t, g, fmt.Sprintf("ip -4 -o addr show dev %s; cat /sys/class/net/%[1]s/address", dev), time.Minute))
		if !ok || got != ip {
			t.Fatalf("%s has %q on %s, its NetworkLease says %s", g.ID, got, dev, ip)
		}
	}
}

// waitLeaseOfInterface is the lease of the interface iface of Machine uid, once it has one.
func waitLeaseOfInterface(t *testing.T, uid, iface string) (lease harness.NetworkLease) {
	t.Helper()
	eventually(t, 3*time.Minute, fmt.Sprintf("the interface %s of %s to have an address", iface, uid), func() (bool, string, error) {
		var leases harness.List[harness.NetworkLease]
		if err := env.Get(ctx, &leases, "-n", ns, harness.ResNetworkLease); err != nil {
			return false, "", err
		}
		for _, l := range leases.Items {
			if l.Spec.MachineID == uid && l.Spec.Interface == iface {
				lease = l
				return true, "", nil
			}
		}
		return false, fmt.Sprintf("%d leases, none of it", len(leases.Items)), nil
	})
	return lease
}

// waitTaps waits until node has n taps of the evpn agent. It looks every second, as the time is of interest.
func waitTaps(t *testing.T, node string, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		now := taps(t, node)
		if len(now) == n {
			return
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			t.Fatalf("%s has the taps %v, want %d", node, now, n)
		}
		time.Sleep(time.Second)
	}
}

// interfaceFree waits until nobody holds the interface iface of Machine uid any more: central
// and cell c have no grant of it, and evpn has no address for it, neither leased nor claimed.
func interfaceFree(t *testing.T, c *harness.Cell, uid, iface string) {
	t.Helper()
	eventually(t, 2*time.Minute, fmt.Sprintf("the interface %s of %s to be free", iface, uid), func() (bool, string, error) {
		var left []string
		for _, scope := range []*harness.Cell{central, c} {
			var grants harness.List[harness.Object]
			if err := env.RuntimeGet(ctx, scope, &grants, "-n", ns, harness.ResNetworkAttachment, "-l", machineUIDLabel+"="+uid); err != nil {
				return false, "", err
			}
			for _, g := range grants.Items {
				if strings.HasSuffix(g.Metadata.Name, "."+iface) {
					left = append(left, g.Metadata.Name)
				}
			}
		}
		for _, res := range []string{harness.ResNetworkLease, harness.ResNetworkAddressClaim} {
			var held harness.List[harness.NetworkLease] // a claim says in the same way whose it is
			if err := env.Get(ctx, &held, "-n", ns, res); err != nil {
				return false, "", err
			}
			for _, h := range held.Items {
				if h.Spec.MachineID == uid && h.Spec.Interface == iface {
					left = append(left, h.Metadata.Name)
				}
			}
		}
		return len(left) == 0, fmt.Sprint(left), nil
	})
}

// noAnswer fails if one of 3 pings from g to ip is answered.
func noAnswer(t *testing.T, from harness.Guest, ip string) {
	t.Helper()
	out, _ := runRC(t, from, "ping -c 3 -w 6 "+ip, time.Minute)
	if _, rx, ok := harness.PingCount(out); !ok || rx != 0 {
		t.Errorf("pings from %s to %s, which is cut off:\n%s", from.ID, ip, out)
	}
}

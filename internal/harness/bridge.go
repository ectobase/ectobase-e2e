// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"log"
	"slices"
	"time"
)

// The lab network of the bridge provider (provider-bridge
// docs/operations.md, "Preparing the hosts"): on every host the operator's
// Linux bridge Bridge, with a fixed MAC, an address and a DHCP server. The
// bridges are not connected to each other: each host has a subnet of its
// own, BridgeSubnet.
const (
	// Bridge is the hosts' bridge, which the provider allows
	// (values/bridge.yaml).
	Bridge = "br0"
	// BridgeCellLabel labels a ComputeCell whose hosts have Bridge: the
	// provider places Machines only there.
	BridgeCellLabel = "bridge.ectobase.dev/" + Bridge
	// bridgeStateDir is the node agent's state on a host.
	bridgeStateDir = "/var/lib/ectobase-bridge"
	// dhcpContainerPrefix, with a host's name, names its DHCP server.
	dhcpContainerPrefix = "ectobase-e2e-dhcp-"
)

// bridgeNumber is host's number among the hosts, from 1.
func bridgeNumber(host string) int { return slices.Index(AllHosts(), host) + 1 }

// BridgeSubnet is the start of every address on host's bridge: "10.30.1.".
func BridgeSubnet(host string) string { return fmt.Sprintf("10.30.%d.", bridgeNumber(host)) }

// BridgeGateway is the address of host's bridge.
func BridgeGateway(host string) string { return BridgeSubnet(host) + "1" }

// bridgeScript makes host's bridge.
func bridgeScript(host string) string {
	return fmt.Sprintf("ip link add name %[1]s address 02:00:00:00:b0:%02[2]x type bridge && ip addr add %[3]s/24 dev %[1]s && ip link set %[1]s up",
		Bridge, bridgeNumber(host), BridgeGateway(host))
}

// dhcpArgs is docker run's command line for host's DHCP server: the
// hostkit's dnsmasq in the host's network namespace, on Bridge only, with
// DNS off. NET_ADMIN is for the ARP entry of a client that has no address
// yet.
func dhcpArgs(ref, host string) []string {
	net := BridgeSubnet(host)
	return []string{"run", "-d", "--name", dhcpContainerPrefix + host, "--label", ContainerLabel + "=1",
		"--network", "container:" + host, "--cap-add", "NET_ADMIN", "--entrypoint", "/opt/e2e/bin/dnsmasq", ref,
		"--keep-in-foreground", "--log-facility=-", "--log-dhcp", "--user=root", "--group=root",
		"--conf-file=/dev/null", "--pid-file=", "--dhcp-leasefile=/tmp/dnsmasq.leases",
		"--port=0", "--no-resolv", "--no-hosts", "--no-ping", "--dhcp-authoritative",
		"--interface=" + Bridge, "--bind-interfaces",
		"--dhcp-range=" + net + "50," + net + "150,255.255.255.0,1h",
		"--dhcp-option=option:router," + BridgeGateway(host)}
}

// CreateBridges makes every host's bridge and starts its DHCP server, as
// the operator prepares the hosts before provider-bridge's agent runs. Both
// go with the environment: the bridge with its node, the container with the
// suite's others.
func CreateBridges(ctx context.Context, e *Env, n *Nix) error {
	ref, err := EnsureHostkit(ctx, e, n)
	if err != nil {
		return err
	}
	for _, h := range AllHosts() {
		if _, err := Run(ctx, "docker", "exec", h, "sh", "-ec", bridgeScript(h)); err != nil {
			return fmt.Errorf("%s's bridge %s: %w", h, Bridge, err)
		}
		if _, err := Run(ctx, "docker", dhcpArgs(ref, h)...); err != nil {
			return fmt.Errorf("%s's DHCP server: %w", h, err)
		}
	}
	// dnsmasq exits at once on a configuration it refuses.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(2 * time.Second):
	}
	for _, h := range AllHosts() {
		if err := checkRunning(ctx, dhcpContainerPrefix+h); err != nil {
			return withContainerLog(ctx, dhcpContainerPrefix+h, err)
		}
		log.Printf("bridge: %s has %s at %s with a DHCP server", h, Bridge, BridgeGateway(h))
	}
	return nil
}

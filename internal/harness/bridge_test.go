// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Every host's bridge has a subnet and a MAC of its own, and its DHCP
// server runs in the host's network namespace and hands out that subnet's
// addresses, never the gateway's.
func TestBridges(t *testing.T) {
	seen := map[string]string{}
	for i, h := range AllHosts() {
		script, args := bridgeScript(h), dhcpArgs("img", h)
		for what, s := range map[string]string{"gateway": BridgeGateway(h), "script": script} {
			if o, ok := seen[s]; ok {
				t.Errorf("%s and %s share the %s %s", o, h, what, s)
			}
			seen[s] = h
		}
		for _, want := range []string{"--network", "container:" + h, "--interface=br0", "dev.ectobase.e2e=1", "img"} {
			if !slices.Contains(args, want) {
				t.Errorf("%s's DHCP server lacks %q: %v", h, want, args)
			}
		}
		if i == 0 {
			if want := "ip link add name br0 address 02:00:00:00:b0:01 type bridge && ip addr add 10.30.1.1/24 dev br0 && ip link set br0 up"; script != want {
				t.Errorf("the script is %q, want %q", script, want)
			}
			if !slices.Contains(args, "--dhcp-range=10.30.1.50,10.30.1.150,255.255.255.0,1h") {
				t.Errorf("the DHCP range: %v", args)
			}
		}
	}
}

// The provider's values allow the bridge the harness makes, and the class
// keeps hostFencing at its default, Required.
func TestBridgeValues(t *testing.T) {
	for file, want := range map[string]string{
		"values/bridge.yaml":     "allowedBridges: [" + Bridge + "]",
		"manifests/central.yaml": "  name: " + BridgeClass + "\nspec:\n  plugin: " + BridgePlugin + "\n  deviceKinds: [TAP]\n",
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", file))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s lacks %q", file, want)
		}
	}
}

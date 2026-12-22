// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/json"
	"testing"
)

// The token reader mounts the broker's token volume read-only, never pulls
// its image, drops every capability and only sleeps: the token leaves it
// through an exec, never its log.
func TestBrokerTokenReader(t *testing.T) {
	b, err := brokerTokenReader("e2e-token-1", "localhost/ectobase-e2e/hostkit:t")
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Spec struct {
			EphemeralContainers []struct {
				Name, Image, ImagePullPolicy string
				Command                      []string
				VolumeMounts                 []struct {
					Name, MountPath string
					ReadOnly        bool
				}
				SecurityContext struct {
					Capabilities struct{ Drop []string }
				}
			}
		}
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Spec.EphemeralContainers) != 1 {
		t.Fatalf("%s", b)
	}
	c := p.Spec.EphemeralContainers[0]
	switch {
	case c.Name != "e2e-token-1", c.Image != "localhost/ectobase-e2e/hostkit:t", c.ImagePullPolicy != "Never":
		t.Fatalf("%s", b)
	case len(c.Command) != 2 || c.Command[0] != "/opt/e2e/bin/sleep":
		t.Fatalf("it does more than sleep: %v", c.Command)
	case len(c.VolumeMounts) != 1 || c.VolumeMounts[0].Name != "central-token" || c.VolumeMounts[0].MountPath != "/token" || !c.VolumeMounts[0].ReadOnly:
		t.Fatalf("mounts %+v", c.VolumeMounts)
	case len(c.SecurityContext.Capabilities.Drop) != 1 || c.SecurityContext.Capabilities.Drop[0] != "ALL":
		t.Fatalf("capabilities %+v", c.SecurityContext)
	}
}

func TestRunningPod(t *testing.T) {
	for out, want := range map[string]string{
		"":                                "",
		"broker-1 2026-12-21T10:00:00Z\n": "",
		"broker-1 2026-12-21T10:00:00Z\nbroker-2": "broker-2",
		"broker-3\n": "broker-3",
	} {
		if got := runningPod(out); got != want {
			t.Errorf("runningPod(%q) = %q, want %q", out, got, want)
		}
	}
}

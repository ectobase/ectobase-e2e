// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"errors"
	"testing"
)

func TestIsNotFound(t *testing.T) {
	for stderr, want := range map[string]bool{
		`Error from server (NotFound): machines.compute.ectobase.dev "vm-a" not found`: true,
		`error: the server doesn't have a resource type "machines"`:                    true,
		`Unable to connect to the server: dial tcp 172.18.0.2:6443: connect: refused`:  false,
	} {
		err := &CmdError{Cmd: "kubectl get", Err: errors.New("exit status 1"), Stderr: stderr}
		if got := IsNotFound(err); got != want {
			t.Errorf("IsNotFound(%q) = %v, want %v", stderr, got, want)
		}
	}
	if IsNotFound(nil) {
		t.Error("IsNotFound(nil)")
	}
}

func TestIsPool(t *testing.T) {
	for c, want := range map[string]bool{CentralCluster: false, PoolACluster: true, PoolBCluster: true, "": false} {
		if got := IsPool(c); got != want {
			t.Errorf("IsPool(%q) = %v, want %v", c, got, want)
		}
	}
}

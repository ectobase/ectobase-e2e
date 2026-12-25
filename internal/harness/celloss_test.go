// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import "testing"

// LossID reads the ID off a Lost=True condition only.
func TestLossID(t *testing.T) {
	cell := func(status, msg string) ComputeCell {
		var cc ComputeCell
		cc.Status.Conditions = []Condition{{Type: "Lost", Status: status, Reason: "HeartbeatLost", Message: msg}}
		return cc
	}
	for _, c := range []struct {
		cc   ComputeCell
		want string
	}{
		{cell("True", "loss 6b1e0f6c-5a3e-4c1e-9d38-0f3a1b2c4d5e: the heartbeat Lease expired at ..."), "6b1e0f6c-5a3e-4c1e-9d38-0f3a1b2c4d5e"},
		{cell("False", "loss 6b1e0f6c-5a3e-4c1e-9d38-0f3a1b2c4d5e: readmitted"), ""},
		{cell("True", "the heartbeat Lease expired"), ""},
		{cell("True", "loss without a colon"), ""},
		{ComputeCell{}, ""},
	} {
		if got := LossID(c.cc); got != c.want {
			t.Errorf("LossID(%+v) = %q, want %q", c.cc.Status.Conditions, got, c.want)
		}
	}
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/json"
	"testing"
	"time"
)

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

// An authority is usable while it is not revoked and validUntil is more
// than the skew and margin ahead; a CellIdentity's status parses into it.
func TestCellAuthority(t *testing.T) {
	var id CellIdentity
	if err := json.Unmarshal([]byte(`{"metadata":{"name":"local"},"status":{"authority":{"validUntil":"2026-12-21T12:00:30Z","message":"renewed"}}}`), &id); err != nil {
		t.Fatal(err)
	}
	a := id.Status.Authority
	at := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	if !a.Valid(at) || !a.Valid(at.Add(26*time.Second)) {
		t.Errorf("%v is not valid at %s or 26 s later", a, at)
	}
	if a.Valid(at.Add(27 * time.Second)) {
		t.Errorf("%v is valid 3 s before it runs out", a)
	}
	revoked := &CellAuthority{RevokedLoss: "x", Message: "revoked"}
	if revoked.Valid(at) || !revoked.Until().IsZero() {
		t.Errorf("a revoked authority %v is valid, or has an end", revoked)
	}
	var none *CellAuthority
	if none.Valid(at) || none.String() != "no authority" {
		t.Errorf("no authority is valid, or reads %q", none.String())
	}
}

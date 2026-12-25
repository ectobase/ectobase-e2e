// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"strings"
)

// A cell's loss (core docs/operations.md, "A Lost cell").
const (
	// CellLostMarker is central's loss marker on a cell's heartbeat Lease
	// (CellLease, in CellNamespace): the loss ID, a UUID. CellReadmitted is
	// the loss ID central readmitted the cell from, written as it removes
	// the marker.
	CellLostMarker = "compute.ectobase.dev/lost"
	CellReadmitted = "compute.ectobase.dev/readmitted"
	// ExclusionConfirmed and Readmit are the operator's two annotations on
	// a Lost ComputeCell, each naming the loss ID: nothing of the cell
	// executes any more (recover), and readmit the cell.
	ExclusionConfirmed = "compute.ectobase.dev/exclusion-confirmed"
	Readmit            = "compute.ectobase.dev/readmit"
	// ReasonAwaitingExclusion is the reason of a Machine's Recovery=False
	// while its cell is Lost and its exclusion is not confirmed.
	ReasonAwaitingExclusion = "AwaitingExclusion"
)

// LossID is the loss ID cc's Lost=True condition names (its message
// starts "loss <ID>:"); "" while cc is not Lost or its message names none.
func LossID(cc ComputeCell) string {
	c := ConditionOf(cc.Status.Conditions, "Lost")
	if c == nil || c.Status != "True" {
		return ""
	}
	rest, ok := strings.CutPrefix(c.Message, "loss ")
	if !ok {
		return ""
	}
	id, _, ok := strings.Cut(rest, ":")
	if !ok {
		return ""
	}
	return id
}

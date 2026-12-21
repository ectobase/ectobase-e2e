// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// A cell's loss and its execution authority (core docs/deployment.md,
// "Execution authority and a cell's loss"; docs/operations.md, "A Lost
// cell").
const (
	// ResCellIdentity is a cell's CellIdentity, local, in the cell: its
	// broker records the cell's execution authority on its status.
	ResCellIdentity = "cellidentities.runtime.ectobase.dev"
	// CellIdentityName is the one CellIdentity of a cell.
	CellIdentityName = "local"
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
	// ReasonAuthorityUnavailable is the reason of an instance copy's
	// Ready=False while a gated operation waits for the cell's authority.
	ReasonAuthorityUnavailable = "AuthorityUnavailable"
	// ReasonAwaitingExclusion is the reason of a Machine's Recovery=False
	// while its cell is Lost and its exclusion is not confirmed.
	ReasonAwaitingExclusion = "AwaitingExclusion"
	// AuthorityMargin is what a consumer takes off validUntil besides the
	// clock skew (core internal/cellauthority): with the suite's 2 s skew,
	// an authority is usable while validUntil is more than 3 s ahead.
	AuthorityMargin = 3 * time.Second
)

// CellIdentity is runtime.ectobase.dev/v1alpha1 CellIdentity (in a cell),
// as far as the suite reads it.
type CellIdentity struct {
	Metadata Meta `json:"metadata"`
	Status   struct {
		Authority *CellAuthority `json:"authority,omitempty"`
	} `json:"status"`
}

// CellAuthority is a CellIdentity's status.authority: until when the cell
// may start new execution, or the loss that revoked it.
type CellAuthority struct {
	ValidUntil  string `json:"validUntil,omitempty"`
	RevokedLoss string `json:"revokedLoss,omitempty"`
	Message     string `json:"message,omitempty"`
}

// Until is ValidUntil parsed; the zero time when it is absent or does not
// parse.
func (a *CellAuthority) Until() time.Time {
	if a == nil || a.ValidUntil == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, a.ValidUntil)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Valid reports whether a consumer at now would use the authority: it is
// not revoked, and validUntil is more than AuthorityMargin ahead.
func (a *CellAuthority) Valid(now time.Time) bool {
	return a != nil && a.RevokedLoss == "" && a.Until().After(now.Add(AuthorityMargin))
}

func (a *CellAuthority) String() string {
	if a == nil {
		return "no authority"
	}
	return fmt.Sprintf("validUntil %q, revokedLoss %q: %s", a.ValidUntil, a.RevokedLoss, a.Message)
}

// CellAuthorityOf reads cell c's execution authority through its
// cell-apiserver (nil when its broker recorded none).
func (e *Env) CellAuthorityOf(ctx context.Context, c *Cell) (*CellAuthority, error) {
	var id CellIdentity
	if err := e.CellGet(ctx, c, &id, ResCellIdentity, CellIdentityName); err != nil {
		return nil, err
	}
	return id.Status.Authority, nil
}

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

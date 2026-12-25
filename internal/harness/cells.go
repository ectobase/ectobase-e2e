// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"strings"
	"time"
)

const (
	// CellNamespace holds each cell's principal ServiceAccount and its
	// heartbeat Lease in central; CellAgentNamespace each cell's credential
	// agent's ServiceAccount, which may only request the principal's
	// tokens (core's chart, templates/cells.yaml).
	CellNamespace      = "ectobase-cells"
	CellAgentNamespace = "ectobase-cell-agents"
	// The Secrets of a cell's broker and credential agent in its
	// namespace (core's chart, cell.central.caSecret and bootstrapSecret).
	CentralCASecret     = "ectobase-central-ca"
	CellBootstrapSecret = "ectobase-cell-bootstrap"
)

// CellLease is cell's heartbeat Lease in CellNamespace, which its broker
// renews (core computev1alpha1.CellLeaseName).
func CellLease(cell string) string { return "cell-" + cell }

// CellNameLabel labels each ComputeCell with its name, so that a Machine
// can select one cell (spec.cellSelector).
const CellNameLabel = "e2e.ectobase.dev/cell"

// cellManifest is the operator's ComputeCell cell, labelled for the evpn
// fabric (provider-evpn docs/operations.md, Step 6), for the bridge its
// hosts have (BridgeCellLabel) and with its name (CellNameLabel). Its host
// ranges are hostRanges (Env.hostRanges).
func cellManifest(cell string, hostRanges []string) []byte {
	var ranges strings.Builder
	for _, r := range hostRanges {
		fmt.Fprintf(&ranges, "  - %s\n", r)
	}
	return fmt.Appendf(nil, `apiVersion: compute.ectobase.dev/v1alpha1
kind: ComputeCell
metadata:
  name: %[1]s
  labels:
    evpn.ectobase.dev/fabric: default
    %[3]s: ""
    %[2]s: %[1]s
spec:
  hostRanges:
%[4]s`, cell, CellNameLabel, BridgeCellLabel, ranges.String())
}

// hostRanges are the addresses of c's hosts, their storage addresses, each as a
// range: the cells' hosts share the kind network, and no address may be in two
// cells' ranges.
func (e *Env) hostRanges(c *Cell) []string {
	var out []string
	for _, h := range c.Hosts {
		out = append(out, e.NodeIPs[h]+"/32")
	}
	return out
}

// cellUIDs are the UIDs of the cells' ComputeCells, by the cell's name.
func (e *Env) cellUIDs(ctx context.Context) (map[string]string, error) {
	uids := map[string]string{}
	for _, c := range Cells {
		var cc ComputeCell
		if err := e.Get(ctx, &cc, ResComputeCell, c.Name); err != nil {
			return nil, err
		}
		uids[c.Name] = cc.Metadata.UID
	}
	return uids, nil
}

// CreateCells registers the cells in central as an operator does: a
// ComputeCell for each. Central's controller manager then makes each
// cell's principal, credential agent ServiceAccount and heartbeat Lease.
func (e *Env) CreateCells(ctx context.Context) error {
	for _, c := range Cells {
		if err := e.Apply(ctx, cellManifest(c.Name, e.hostRanges(c))); err != nil {
			return fmt.Errorf("the ComputeCell %s: %w", c.Name, err)
		}
	}
	return nil
}

// cellCentralSecrets gives cell c its way to central, in its namespace:
// the Secret CellBootstrapSecret with a token of the cell's credential
// agent ServiceAccount (which the controller manager makes once the cell
// exists), and CentralCASecret with central's CA (ca.crt), which signed
// the kube-apiserver's certificate for CentralServer too.
func cellCentralSecrets(ctx context.Context, e *Env, c *Cell) error {
	var token string
	start := time.Now()
	if err := Wait(ctx, 2*time.Minute, 2*time.Second, "the credential agent ServiceAccount "+CellAgentNamespace+"/"+c.Name, func(ctx context.Context) (bool, error) {
		var err error
		token, err = e.Kubectl(ctx, cellBootstrapTokenArgs(c)...)
		return err == nil, err
	}); err != nil {
		return err
	}
	log.Printf("%s's bootstrap token (after %s)", c.Name, time.Since(start).Round(time.Second))
	caB64, err := e.Kubectl(ctx, "config", "view", "--raw", "--minify", "-o", "jsonpath={.clusters[0].cluster.certificate-authority-data}")
	if err != nil {
		return err
	}
	ca, err := base64.StdEncoding.DecodeString(strings.TrimSpace(caB64))
	if err != nil {
		return err
	}
	if err := e.ApplySecret(ctx, c.Namespace, CellBootstrapSecret, "Opaque", map[string][]byte{"token": []byte(strings.TrimSpace(token))}); err != nil {
		return err
	}
	return e.ApplySecret(ctx, c.Namespace, CentralCASecret, "Opaque", map[string][]byte{"ca.crt": ca})
}

// cellBootstrapTokenArgs are kubectl's arguments (in central) that request
// the bootstrap token of cell c's credential agent: valid for
// credentialLifetime, as the cells' certificates, so that a kept
// environment (E2E_KEEP=1, make e2e-up) works for 7 days and then needs a
// new Up. The agent renews the broker's own tokens from it.
func cellBootstrapTokenArgs(c *Cell) []string {
	return []string{"-n", CellAgentNamespace, "create", "token", c.Name,
		"--duration=" + credentialLifetime.String()}
}

// cellConditions are the conditions central requires of a cell to place
// on it (core cell.PlaceableConditions), and RecoveryControllerReady:
// the broker derives it from the cell controller manager's progress Lease,
// and without it no lost host is recovered (cell-controllers spec §5.3).
var cellConditions = []string{"Registered", "Connected", "HealthReported", "SchedulingReady", "RecoveryControllerReady"}

// cellNotReady is nil when every condition of cellConditions is True on
// cc, else an error with the first one that is not and its reason and
// message.
func cellNotReady(cc ComputeCell) error {
	for _, t := range cellConditions {
		c := ConditionOf(cc.Status.Conditions, t)
		switch {
		case c == nil:
			return fmt.Errorf("the ComputeCell %s has no %s condition", cc.Metadata.Name, t)
		case c.Status != "True":
			return fmt.Errorf("the ComputeCell %s is not %s (%s): %s: %s", cc.Metadata.Name, t, c.Status, c.Reason, c.Message)
		}
	}
	return nil
}

// ElectionNamespace is the cell's namespace of its controllers' election
// and progress Leases (core runtimev1alpha1.DefaultElectionNamespace).
const ElectionNamespace = "ectobase-election"

// CellProcess is one of a cell's three controller processes: its
// Deployment in the cell's namespace, its election Lease and, but for the
// broker, its progress Lease (core policy.ControllerLeases).
type CellProcess struct {
	Deployment, Election, Progress string
}

// CellProcesses are the cell's three controller processes.
var CellProcesses = []CellProcess{
	{"ectobase-broker", "ectobase-broker.ectobase.dev", ""},
	{"ectobase-cell-scheduler", "ectobase-cell-scheduler.ectobase.dev", "ectobase-cell-scheduler-progress"},
	{"ectobase-cell-controller-manager", "ectobase-cell-controller-manager.ectobase.dev", "ectobase-cell-controller-manager-progress"},
}

// cellProcessesNotReady is nil when, in the cell's election Leases at now,
// each of CellProcesses is elected (its election Lease held), the three by
// distinct holders, and each progress Lease is held by its process's
// election holder and was renewed within its duration; else an error with
// the first that is not.
func cellProcessesNotReady(leases []Lease, now time.Time) error {
	byName := map[string]Lease{}
	for _, l := range leases {
		byName[l.Metadata.Name] = l
	}
	holders := map[string]string{}
	for _, p := range CellProcesses {
		e, ok := byName[p.Election]
		switch {
		case !ok:
			return fmt.Errorf("%s: no election Lease %s/%s", p.Deployment, ElectionNamespace, p.Election)
		case e.Spec.HolderIdentity == "":
			return fmt.Errorf("%s: its election Lease %s has no holder", p.Deployment, p.Election)
		}
		if other, ok := holders[e.Spec.HolderIdentity]; ok {
			return fmt.Errorf("%s and %s are both held by %s", other, p.Election, e.Spec.HolderIdentity)
		}
		holders[e.Spec.HolderIdentity] = p.Election
		if p.Progress == "" {
			continue
		}
		pl, ok := byName[p.Progress]
		switch {
		case !ok:
			return fmt.Errorf("%s: no progress Lease %s/%s", p.Deployment, ElectionNamespace, p.Progress)
		case pl.Spec.HolderIdentity != e.Spec.HolderIdentity:
			return fmt.Errorf("%s: its progress Lease is held by %q, its election Lease by %q", p.Deployment, pl.Spec.HolderIdentity, e.Spec.HolderIdentity)
		}
		renewed, err := time.Parse(time.RFC3339Nano, pl.Spec.RenewTime)
		if err != nil {
			return fmt.Errorf("%s: its progress Lease's renewTime %q: %w", p.Deployment, pl.Spec.RenewTime, err)
		}
		if d := time.Duration(pl.Spec.LeaseDurationSeconds) * time.Second; now.Sub(renewed) > d {
			return fmt.Errorf("%s: its progress Lease was renewed %s ago, its duration is %s", p.Deployment, now.Sub(renewed).Round(time.Second), d)
		}
	}
	return nil
}

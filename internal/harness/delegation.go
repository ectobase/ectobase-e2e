// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// DelegationEnv is the opt-in of delegation: with "1", Up makes an environment
// whose cells may run and move Machines by themselves. Off (unset, "" or "0"), the
// environment is the supported one: central runs every Machine.
//
// Core has no switch of its own (its docs/deployment.md, "Turning on
// delegation"). On, the opt-in sets what that takes:
//   - ceph's volumeprovider and evpn's controller offer delegation
//     (enableDelegation) and serve every cell directly (cells), each with a
//     client certificate of the cell's CA (providerSecrets);
//   - the MachineClass DelegatedClass asks for it (manifests/delegation.yaml).
//     Machines of MachineClass stay central's.
//
// WaitReady then fails unless every one of these took effect (waitDelegation).
const DelegationEnv = "E2E_DELEGATION"

// DelegatedClass is MachineClass with recovery.delegated.
const DelegatedClass = MachineClass + "-delegated"

// DelegationWanted reads DelegationEnv.
func DelegationWanted() (bool, error) { return optIn(DelegationEnv) }

// CheckDelegation fails when e was made with another DelegationEnv than the
// caller's.
func (e *Env) CheckDelegation() error {
	return checkOptIn(DelegationEnv, "delegation", e.Delegation)
}

// cellProvider is a provider that serves the cells directly: its client
// certificate in a CellPKI, the certificate's CN, the prefix of its Secrets in
// ProvidersNamespace, and the Lease that it renews in each cell's
// ElectionNamespace.
type cellProvider struct{ cert, user, secret, lease string }

var (
	cephInCell = cellProvider{"provider-ceph", "system:provider:volumepool/" + VolumePool, VolumePool, "volume-pool." + VolumePool}
	evpnInCell = cellProvider{"provider-evpn", "system:provider:" + NetworkPlugin, "evpn", "network-plugin." + NetworkPlugin}

	cellProviders = []cellProvider{cephInCell, evpnInCell}
)

// secretFor is the Secret with p's kubeconfig for cell c.
func (p cellProvider) secretFor(c *Cell) string { return p.secret + "-" + c.Name }

// providerSecrets makes, in ProvidersNamespace, each provider's kubeconfig for
// each cell, with its certificate from the cell's PKI (CellPKI).
func providerSecrets(ctx context.Context, e *Env, pkis map[*Cell]map[string][]byte) error {
	for _, c := range Cells {
		for _, p := range cellProviders {
			if err := e.ApplySecret(ctx, ProvidersNamespace, p.secretFor(c), "Opaque", map[string][]byte{
				"kubeconfig": CellKubeconfig(e.CellServer(c), pkis[c], p.cert),
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// delegationValues are helm's extra arguments for p's release with delegation on:
// enable, the chart's switch, and cells, its list of the cells that p serves, each
// by the UID of its ComputeCell (uids, by the cell's name) and with the host ranges
// of that. Off, there are none.
func (e *Env) delegationValues(p cellProvider, enable, cells string, uids map[string]string) ([]string, error) {
	if !e.Delegation {
		return nil, nil
	}
	var list []map[string]any
	for _, c := range Cells {
		uid := uids[c.Name]
		if uid == "" {
			return nil, fmt.Errorf("the ComputeCell %s has no UID", c.Name)
		}
		list = append(list, map[string]any{"name": c.Name, "uid": uid, "hostRanges": e.hostRanges(c), "kubeconfigSecret": p.secretFor(c)})
	}
	b, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	return []string{"--set", enable + "=true", "--set-json", cells + "=" + string(b)}, nil
}

// prepareDelegation makes DelegatedClass and the providers' Secrets, from the cells'
// PKIs, and returns helm's extra arguments for evpn's release. The ComputeCells exist.
func prepareDelegation(ctx context.Context, e *Env, pkis map[*Cell]map[string][]byte) ([]string, error) {
	manifest, err := os.ReadFile(filepath.Join(e.Repo, "manifests", "delegation.yaml"))
	if err != nil {
		return nil, err
	}
	if err := e.Apply(ctx, manifest); err != nil {
		return nil, err
	}
	if err := providerSecrets(ctx, e, pkis); err != nil {
		return nil, err
	}
	uids, err := e.cellUIDs(ctx)
	if err != nil {
		return nil, err
	}
	return e.delegationValues(evpnInCell, "controller.enableDelegation", "controller.cells", uids)
}

// delegationCapability is what a VolumePool or a NetworkPlugin has that takes part
// in delegation.
const delegationCapability = "delegation"

// waitDelegation waits until both providers offer delegation and serve every cell.
// Without it a delegated Machine would not start, or wait in its cell for a
// provider.
func (e *Env) waitDelegation(ctx context.Context) error {
	err := Wait(ctx, 5*time.Minute, 3*time.Second, "the providers to offer delegation and to serve every cell", func(ctx context.Context) (bool, error) {
		var pool, plugin ProviderObject
		if err := errors.Join(e.Get(ctx, &pool, ResVolumePool, VolumePool), e.Get(ctx, &plugin, ResNetworkPlugin, NetworkPlugin)); err != nil {
			return false, err
		}
		leases := map[string][]Lease{}
		for _, c := range Cells {
			var l List[Lease]
			if err := e.CellGet(ctx, c, &l, "-n", ElectionNamespace, ResLease); err != nil {
				return false, err
			}
			leases[c.Name] = l.Items
		}
		err := delegationMissing([]ProviderObject{pool, plugin}, leases, time.Now())
		return err == nil, err
	})
	if err != nil {
		return fmt.Errorf("%s=1: %w", DelegationEnv, err)
	}
	log.Printf("ready: delegation is ON: %s and %s offer it and serve every cell", VolumePool, NetworkPlugin)
	return nil
}

// delegationMissing names which of providers does not offer delegation, and which
// provider has no Lease in a cell (leases, by the cell's name) or none that is
// fresh at now. It is nil when nothing is missing.
func delegationMissing(providers []ProviderObject, leases map[string][]Lease, now time.Time) error {
	var errs []error
	for _, p := range providers {
		if !slices.Contains(p.Status.Capabilities, delegationCapability) {
			errs = append(errs, fmt.Errorf("%s does not offer %s: it has %v", p.Metadata.Name, delegationCapability, p.Status.Capabilities))
		}
	}
	for _, c := range Cells {
		for _, p := range cellProviders {
			i := slices.IndexFunc(leases[c.Name], func(l Lease) bool { return l.Metadata.Name == p.lease })
			if i < 0 {
				errs = append(errs, fmt.Errorf("%s has no Lease %s/%s: %s does not serve it", c.Name, ElectionNamespace, p.lease, p.user))
				continue
			}
			s := leases[c.Name][i].Spec
			renewed, err := time.Parse(time.RFC3339Nano, s.RenewTime)
			if err != nil || s.HolderIdentity == "" || now.Sub(renewed) > time.Duration(s.LeaseDurationSeconds)*time.Second {
				errs = append(errs, fmt.Errorf("%s's Lease %s is not fresh: %+v", c.Name, p.lease, s))
			}
		}
	}
	return errors.Join(errs...)
}

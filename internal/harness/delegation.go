// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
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
//     (enableDelegation) and serve every cell directly, which they find in
//     central. Each has one certificate for all of them, of the providers' CA
//     (providerSecrets);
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

// cellProvider is a provider that serves the cells directly: the CN of its
// certificate for them, the certificate's Secret in ProvidersNamespace (the name is
// the chart's), and the Lease that it renews in each cell's ElectionNamespace.
type cellProvider struct{ user, secret, lease string }

var cellProviders = []cellProvider{
	{"system:provider:volumepool/" + VolumePool, "ceph-volumeprovider-" + VolumePool + "-cells", "volume-pool." + VolumePool},
	{"system:provider:" + NetworkPlugin, "evpn-controller-cells", "network-plugin." + NetworkPlugin},
}

// providerCASecret has the providers' CA in ProvidersNamespace, for central's
// controller manager (core's chart, providerCA.names: [a]).
const providerCASecret = "ectobase-provider-ca-a"

// providerSecrets makes the providers' CA known to central, which gives it to every
// cell, and with delegation on each provider's certificate of it. Core's release
// made ProvidersNamespace.
func providerSecrets(ctx context.Context, e *Env) error {
	files, err := ProvidersPKI(time.Now())
	if err != nil {
		return err
	}
	if err := e.ApplySecret(ctx, ProvidersNamespace, providerCASecret, "Opaque", map[string][]byte{"tls.crt": files["ca.crt"]}); err != nil {
		return err
	}
	if !e.Delegation {
		return nil
	}
	for _, p := range cellProviders {
		if err := e.ApplySecret(ctx, ProvidersNamespace, p.secret, "Opaque", tlsFiles(files, p.secret)); err != nil {
			return err
		}
	}
	return nil
}

// delegationValues are helm's extra arguments for a provider's release with
// delegation on: enable is the chart's switch. Off, there are none.
func (e *Env) delegationValues(enable string) []string {
	if !e.Delegation {
		return nil
	}
	return []string{"--set", enable + "=true"}
}

// createDelegatedClass makes DelegatedClass.
func createDelegatedClass(ctx context.Context, e *Env) error {
	manifest, err := os.ReadFile(filepath.Join(e.Repo, "manifests", "delegation.yaml"))
	if err != nil {
		return err
	}
	return e.Apply(ctx, manifest)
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

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"
)

// Every Machine of the suite is delegated: central gives it to a cell, and the cell
// runs and recovers it by itself. That takes, besides core:
//   - ceph's volumeprovider and evpn's controller offer delegation
//     (enableDelegation in values/ceph.yaml and values/evpn.yaml) and serve every
//     cell directly, which they find in central. Each has one certificate for all of
//     them, of the providers' CA (providerSecrets);
//   - the MachineClass asks for it (manifests/central.yaml).
//
// WaitReady fails unless the providers do so (waitDelegation).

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
// cell, and gives each provider its certificate of it. Core's release made
// ProvidersNamespace.
func providerSecrets(ctx context.Context, e *Env) error {
	files, err := ProvidersPKI(time.Now())
	if err != nil {
		return err
	}
	if err := e.ApplySecret(ctx, ProvidersNamespace, providerCASecret, "Opaque", map[string][]byte{"tls.crt": files["ca.crt"]}); err != nil {
		return err
	}
	for _, p := range cellProviders {
		if err := e.ApplySecret(ctx, ProvidersNamespace, p.secret, "Opaque", tlsFiles(files, p.secret)); err != nil {
			return err
		}
	}
	return nil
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
		return fmt.Errorf("delegation: %w", err)
	}
	log.Printf("ready: %s and %s offer delegation and serve every cell", VolumePool, NetworkPlugin)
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

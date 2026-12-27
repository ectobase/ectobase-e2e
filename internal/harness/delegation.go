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
// runs and recovers it by itself. For that ceph's volumeprovider and evpn's controller
// serve every cell directly, which they find in central. Each has one certificate for all
// of them, of the providers' CA (providerSecrets). WaitReady fails unless they do so
// (waitServing).

// cellProvider is a provider that serves the cells directly: its object in central, the CN
// of its certificate for the cells, and the certificate's Secret in ProvidersNamespace (the
// name is the chart's).
type cellProvider struct{ kind, name, user, secret string }

var cellProviders = []cellProvider{
	{KindVolumePool, VolumePool, "system:provider:volumepool/" + VolumePool, "ceph-volumeprovider-" + VolumePool + "-cells"},
	{KindNetworkPlugin, NetworkPlugin, "system:provider:" + NetworkPlugin, "evpn-controller-cells"},
}

// providerCASecret has the providers' CA in ProvidersNamespace, for central's
// controller manager (core's chart, providerCA.names: [a]).
const providerCASecret = "ectobase-provider-ca-a"

// providerSecrets makes the providers' CA known to central, which gives it to every
// cell, and gives each provider its certificate of it. Core's release made
// ProvidersNamespace.
func providerSecrets(ctx context.Context, e *Env) error {
	files, err := ProvidersPKI(e.cellProviders(), time.Now())
	if err != nil {
		return err
	}
	if err := e.ApplySecret(ctx, ProvidersNamespace, providerCASecret, "Opaque", map[string][]byte{"tls.crt": files["ca.crt"]}); err != nil {
		return err
	}
	for _, p := range e.cellProviders() {
		if err := e.ApplySecret(ctx, ProvidersNamespace, p.secret, "Opaque", tlsFiles(files, p.secret)); err != nil {
			return err
		}
	}
	return nil
}

// waitServing waits until central has every provider as one that serves each cell: its
// Lease in the cell is live, and it is well on a healthy host there. Central gives a cell
// no Machine before.
func (e *Env) waitServing(ctx context.Context) error {
	if err := Wait(ctx, 5*time.Minute, 3*time.Second, "the providers to serve every cell", func(ctx context.Context) (bool, error) {
		var errs []error
		for _, c := range Cells {
			var cc ComputeCell
			if err := e.Get(ctx, &cc, ResComputeCell, c.Name); err != nil {
				return false, err
			}
			errs = append(errs, notServing(e.cellProviders(), cc))
		}
		err := errors.Join(errs...)
		return err == nil, err
	}); err != nil {
		return err
	}
	log.Printf("ready: %s and %s serve every cell", VolumePool, NetworkPlugin)
	return nil
}

// notServing names those of providers that cc does not list as serving it, nil for none.
func notServing(providers []cellProvider, cc ComputeCell) error {
	var errs []error
	for _, p := range providers {
		if !slices.Contains(cc.Status.ServingProviders, ServingProvider{Kind: p.kind, Name: p.name}) {
			errs = append(errs, fmt.Errorf("the %s %s does not serve %s, by its ComputeCell: %+v", p.kind, p.name, cc.Metadata.Name, cc.Status.ServingProviders))
		}
	}
	return errors.Join(errs...)
}

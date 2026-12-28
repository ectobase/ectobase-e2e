// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
)

// Every Machine of the suite is delegated: central gives it to a cell, and the cell
// runs and recovers it by itself. For that ceph's volumeprovider and evpn's controller
// serve every cell directly, which they find in central. Each has one certificate for all
// of them, which its chart requests from the providers' CA. WaitReady fails unless they
// do so (waitServing).

// cellProvider is a provider that serves the cells directly: its object in central.
type cellProvider struct{ kind, name string }

var cellProviders = []cellProvider{
	{KindVolumePool, VolumePool},
	{KindNetworkPlugin, NetworkPlugin},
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
	var names []string
	for _, p := range e.cellProviders() {
		names = append(names, p.name)
	}
	log.Printf("ready: %s serve every cell", strings.Join(names, ", "))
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

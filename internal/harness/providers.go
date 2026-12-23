// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// The kinds of a provider report's spec.providerRef.
const (
	KindVolumePool     = "VolumePool"
	KindNetworkPlugin  = "NetworkPlugin"
	KindMachineRuntime = "MachineRuntime"
)

// VolumeDriver is the volume connection driver of provider-ceph, which a
// host's volume plugin must serve.
const VolumeDriver = "ceph-rbd"

// CentralProvider is a provider registered in central: a VolumePool or a
// NetworkPlugin, Resource its resource.
type CentralProvider struct {
	Kind, Name, Resource string
}

// CentralProviders are the suite's central providers, which every host is
// assessed by.
var CentralProviders = []CentralProvider{
	{KindVolumePool, VolumePool, ResVolumePool},
	{KindNetworkPlugin, NetworkPlugin, ResNetworkPlugin},
	{KindNetworkPlugin, BridgePlugin, ResNetworkPlugin},
}

// ProviderObject is a VolumePool (storage.ectobase.dev/v1alpha1) or a
// NetworkPlugin (networking.ectobase.dev/v1alpha1), as far as the suite
// reads it.
type ProviderObject struct {
	Metadata Meta `json:"metadata"`
	Status   struct {
		Capabilities []string    `json:"capabilities"`
		Conditions   []Condition `json:"conditions"`
	} `json:"status"`
}

// HostProviderStatus is runtime.ectobase.dev/v1alpha1 HostProviderStatus:
// a provider's report on one incarnation of a host, in central and, as a
// copy, in the host's cell.
type HostProviderStatus struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		HostRef     ObjectRef `json:"hostRef"`
		ProviderRef struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"providerRef"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration int64       `json:"observedGeneration"`
		Conditions         []Condition `json:"conditions"`
	} `json:"status"`
}

// ObjectRef names an object with its UID.
type ObjectRef struct {
	Name string `json:"name"`
	UID  string `json:"uid"`
}

// NotReady is nil when the report is current (the provider assessed its
// generation) and Ready, else an error that says why it is not.
func (r HostProviderStatus) NotReady() error {
	who := fmt.Sprintf("the report of %s %s on %s", r.Spec.ProviderRef.Kind, r.Spec.ProviderRef.Name, r.Spec.HostRef.Name)
	c := ConditionOf(r.Status.Conditions, "Ready")
	switch {
	case r.Status.ObservedGeneration != r.Metadata.Generation || r.Metadata.Generation == 0:
		return fmt.Errorf("%s is stale: of generation %d, not %d", who, r.Status.ObservedGeneration, r.Metadata.Generation)
	case c == nil:
		return fmt.Errorf("%s has no Ready condition", who)
	case c.Status != "True":
		return fmt.Errorf("%s is not Ready (%s): %s: %s", who, c.Status, c.Reason, c.Message)
	}
	return nil
}

// providersNotReady is nil when host h can take any Machine of the suite:
// it lists every network plugin and a plugin of VolumeDriver, each Ready,
// and every central provider and its machine runtime report it Ready. Else
// the error names the first that is not.
func providersNotReady(h Host, reports []HostProviderStatus) error {
	for _, p := range CentralProviders {
		if p.Kind != KindNetworkPlugin {
			continue
		}
		i := slices.IndexFunc(h.Status.NetworkPlugins, func(np HostPlugin) bool { return np.Name == p.Name })
		if i < 0 || !h.Status.NetworkPlugins[i].Ready {
			return fmt.Errorf("the Host %s has no Ready network plugin %s: %+v", h.Metadata.Name, p.Name, h.Status.NetworkPlugins)
		}
	}
	if !slices.ContainsFunc(h.Status.VolumePlugins, func(vp HostPlugin) bool { return vp.Ready && slices.Contains(vp.Drivers, VolumeDriver) }) {
		return fmt.Errorf("the Host %s has no Ready volume plugin of driver %s: %+v", h.Metadata.Name, VolumeDriver, h.Status.VolumePlugins)
	}
	// The machine runtime's report is the host's own, whatever its name.
	for _, p := range append(slices.Clone(CentralProviders), CentralProvider{Kind: KindMachineRuntime}) {
		i := slices.IndexFunc(reports, func(r HostProviderStatus) bool {
			return r.Spec.HostRef.UID == h.Metadata.UID && r.Spec.ProviderRef.Kind == p.Kind && (p.Name == "" || r.Spec.ProviderRef.Name == p.Name)
		})
		if i < 0 {
			return fmt.Errorf("no report of %s %s on the Host %s", p.Kind, p.Name, h.Metadata.Name)
		}
		if err := reports[i].NotReady(); err != nil {
			return err
		}
	}
	return nil
}

// WaitHostProviders waits until every host of cell c can take any Machine
// of the suite (providersNotReady), read through the cell: what its host
// scheduler decides by.
func (e *Env) WaitHostProviders(ctx context.Context, c *Cell, timeout time.Duration) error {
	return Wait(ctx, timeout, 3*time.Second, "every provider to report "+c.Name+"'s hosts Ready", func(ctx context.Context) (bool, error) {
		var reports List[HostProviderStatus]
		if err := e.CellGet(ctx, c, &reports, ResHostProviderStatus); err != nil {
			return false, err
		}
		for _, name := range c.Hosts {
			var h Host
			if err := e.CellGet(ctx, c, &h, ResHost, name); err != nil {
				return false, err
			}
			if err := providersNotReady(h, reports.Items); err != nil {
				return false, err
			}
		}
		return true, nil
	})
}

// waitCentralProviders waits until every central provider is registered
// (its release's hook made its object) and Ready.
func (e *Env) waitCentralProviders(ctx context.Context) error {
	for _, p := range CentralProviders {
		if err := Wait(ctx, 5*time.Minute, 3*time.Second, "the "+p.Kind+" "+p.Name+" Ready", func(ctx context.Context) (bool, error) {
			var o ProviderObject
			if err := e.Get(ctx, &o, p.Resource, p.Name); err != nil {
				return false, err
			}
			if !IsTrue(o.Status.Conditions, "Ready") {
				return false, fmt.Errorf("the %s %s is not Ready: %+v", p.Kind, p.Name, o.Status.Conditions)
			}
			return true, nil
		}); err != nil {
			return err
		}
	}
	return nil
}

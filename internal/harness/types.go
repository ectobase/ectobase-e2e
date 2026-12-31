// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The resources the suite reads, fully qualified (Kubernetes has its own
// volumeattachments).
const (
	ResMachine             = "machines.compute.ectobase.dev"
	ResComputeCell         = "computecells.compute.ectobase.dev"
	ResMachineInstance     = "machineinstances.runtime.ectobase.dev"
	ResNetworkAttachment   = "networkattachments.runtime.ectobase.dev"
	ResVolumeAttachment    = "volumeattachments.runtime.ectobase.dev"
	ResFence               = "fences.runtime.ectobase.dev"
	ResHost                = "hosts.runtime.ectobase.dev"
	ResCellConfiguration   = "cellconfigurations.runtime.ectobase.dev"
	ResHostAllocation      = "hostallocations.runtime.ectobase.dev"
	ResHostProviderStatus  = "hostproviderstatuses.runtime.ectobase.dev"
	ResLease               = "leases.coordination.k8s.io"
	ResVolume              = "volumes.storage.ectobase.dev"
	ResVolumePool          = "volumepools.storage.ectobase.dev"
	ResNetworkPlugin       = "networkplugins.networking.ectobase.dev"
	ResNetwork             = "networks.evpn.ectobase.dev"
	ResNetworkLease        = "networkleases.evpn.ectobase.dev"
	ResFabricSubject       = "fabricsubjects.evpn.ectobase.dev"
	ResVPC                 = "vpcs.ovn.ectobase.dev"
	ResSubnet              = "subnets.ovn.ectobase.dev"
	ResSecurityGroup       = "securitygroups.ovn.ectobase.dev"
	ResLoadBalancer        = "loadbalancers.ovn.ectobase.dev"
	ResNetworkInterface    = "networkinterfaces.ovn.ectobase.dev"
	ResNetworkAddressClaim = "networkaddressclaims.evpn.ectobase.dev"
)

// Get reads an object or a list (kubectl get … -o json) of the cluster
// into into.
func (e *Env) Get(ctx context.Context, into any, args ...string) error {
	out, err := e.Kubectl(ctx, append(append([]string{"get"}, args...), "-o", "json")...)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(out), into)
}

// CellGet is Get through cell c's cell-apiserver (CellKubectl).
func (e *Env) CellGet(ctx context.Context, c *Cell, into any, args ...string) error {
	out, err := e.CellKubectl(ctx, c, append(append([]string{"get"}, args...), "-o", "json")...)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(out), into)
}

// RuntimeGet is Get where runtime.ectobase.dev objects are: cell c, or
// central when c is nil (RuntimeKubectl).
func (e *Env) RuntimeGet(ctx context.Context, c *Cell, into any, args ...string) error {
	if c != nil {
		return e.CellGet(ctx, c, into, args...)
	}
	return e.Get(ctx, into, args...)
}

// Meta is the part of the metadata the suite reads.
type Meta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace,omitempty"`
	UID               string            `json:"uid"`
	Generation        int64             `json:"generation,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	Annotations       map[string]string `json:"annotations,omitempty"`
	DeletionTimestamp string            `json:"deletionTimestamp,omitempty"`
}

// Condition is a metav1.Condition.
type Condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// ConditionOf is the condition of type typ, or nil.
func ConditionOf(conds []Condition, typ string) *Condition {
	for i := range conds {
		if conds[i].Type == typ {
			return &conds[i]
		}
	}
	return nil
}

// IsTrue reports whether conds has typ with status True.
func IsTrue(conds []Condition, typ string) bool {
	c := ConditionOf(conds, typ)
	return c != nil && c.Status == "True"
}

// List is a kubectl get list.
type List[T any] struct {
	Items []T `json:"items"`
}

// Object is any object, by its metadata.
type Object struct {
	Metadata Meta `json:"metadata"`
}

// Machine is compute.ectobase.dev/v1alpha1 Machine, as far as the suite reads it.
type Machine struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		Power        string         `json:"power"`
		CellSelector map[string]any `json:"cellSelector,omitempty"`
	} `json:"spec"`
	Status MachineStatus `json:"status"`
}

// MachineStatus is a Machine's status. Epoch is that of its assignment to a cell: it
// changes when the Machine gets a new assignment, for a planned move, after the loss of a
// cell, or as its cell gave it back. The epochs from there to DelegatedUpToEpoch are the
// cell's, and ExecutionEpoch is the one of them that it runs, as it reported last.
// InterfacesUpToEpoch is the end of the last range of an interface that was added later.
type MachineStatus struct {
	State               string           `json:"state"`
	Host                string           `json:"host"`
	Epoch               int64            `json:"epoch"`
	DelegatedUpToEpoch  int64            `json:"delegatedUpToEpoch"`
	InterfacesUpToEpoch int64            `json:"interfacesUpToEpoch"`
	ExecutionEpoch      int64            `json:"executionEpoch"`
	Responsible         *Responsible     `json:"responsible,omitempty"`
	Migration           *MigrationStatus `json:"migration,omitempty"`
	Volumes             []MachineVolume  `json:"volumes,omitempty"`
	Conditions          []Condition      `json:"conditions"`
}

// UsedUpToEpoch is the last epoch that anything of the Machine may have. Central goes on above it.
func (s MachineStatus) UsedUpToEpoch() int64 { return max(s.DelegatedUpToEpoch, s.InterfacesUpToEpoch) }

// MachineVolume is what a Machine says of one of its disks: whether the VM has it, under
// which serial number, and what it waits for.
type MachineVolume struct {
	Name      string `json:"name"`
	VolumeUID string `json:"volumeUID,omitempty"`
	Serial    string `json:"serial,omitempty"`
	Attached  bool   `json:"attached"`
	Message   string `json:"message,omitempty"`
}

// Responsible is who has a Machine: a cell or "central". Name is empty while the
// Machine changes hands, and MovingTo is where it goes.
type Responsible struct {
	Name       string `json:"name,omitempty"`
	MovingTo   string `json:"movingTo,omitempty"`
	SinceEpoch int64  `json:"sinceEpoch,omitempty"`
}

// String is the name, with "->" and the cell it goes to if there is one.
func (r *Responsible) String() string {
	switch {
	case r == nil:
		return ""
	case r.MovingTo != "":
		return r.Name + "->" + r.MovingTo
	}
	return r.Name
}

// AssignmentRef is spec.assignmentRef of what a cell made of its own for a delegated
// Machine, its runs and their grants: central's object that it stands for. GrantUID is
// a grant's.
type AssignmentRef struct {
	Name     string `json:"name"`
	GrantUID string `json:"grantUID,omitempty"`
}

// VolumePromoted reports whether a VolumeAttachment with these spec.epoch and
// status.promotedEpoch was promoted, as a live migration's target is. A volume counts
// epochs of its own, which are not those of the Machine: they differ after a move to another
// cell, for example.
func VolumePromoted(epoch, promoted int64) bool { return epoch > 0 && promoted == epoch }

// Instance is runtime.ectobase.dev/v1alpha1 MachineInstance, as far as a run of it is
// found by it.
type Instance struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		Role          string         `json:"role"`
		Epoch         int64          `json:"epoch"`
		AssignmentRef *AssignmentRef `json:"assignmentRef,omitempty"`
	} `json:"spec"`
	Status struct {
		State       string       `json:"state"`
		Host        string       `json:"host"`
		Responsible *Responsible `json:"responsible,omitempty"`
		// Execution is what an assignment's cell runs of it.
		Execution *struct {
			Epoch int64 `json:"epoch"`
		} `json:"execution,omitempty"`
	} `json:"status"`
}

// MigrationStatus is a Machine's status.migration; an attempt is in
// progress while Phase is set.
type MigrationStatus struct {
	Phase       string `json:"phase"`
	Mode        string `json:"mode"`
	Trigger     string `json:"trigger"`
	TargetEpoch int64  `json:"targetEpoch"`
	SourceEpoch int64  `json:"sourceEpoch"`
	// LiveAttempts counts the failed live attempts from SourceEpoch; an
	// ended attempt keeps it, and its SourceEpoch.
	LiveAttempts int32 `json:"liveAttempts"`
	// OfflineReason is why an Auto attempt runs Offline ("live refused:
	// <refusal>", say); set while the attempt runs, cleared when it ends.
	OfflineReason string `json:"offlineReason"`
	Message       string `json:"message"`
}

// Host is runtime.ectobase.dev/v1alpha1 Host (in a cell).
type Host struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		Drain bool `json:"drain"`
	} `json:"spec"`
	Status struct {
		Addresses []string `json:"addresses"`
		// HostGeneration names the present stretch of the host's work.
		HostGeneration struct {
			Name string `json:"name"`
		} `json:"hostGeneration"`
		// NetworkPlugins and VolumePlugins are the plugins the host's
		// computelet found by their sockets.
		NetworkPlugins []HostPlugin `json:"networkPlugins"`
		VolumePlugins  []HostPlugin `json:"volumePlugins"`
		Conditions     []Condition  `json:"conditions"`
	} `json:"status"`
}

// HostPlugin is a network or volume plugin of a Host; Drivers are a volume
// plugin's.
type HostPlugin struct {
	Name    string   `json:"name"`
	Drivers []string `json:"drivers"`
	Ready   bool     `json:"ready"`
}

// HasNetworkPlugin reports whether the host's network plugin name is Ready.
func (h Host) HasNetworkPlugin(name string) bool {
	return slices.ContainsFunc(h.Status.NetworkPlugins, func(p HostPlugin) bool { return p.Ready && p.Name == name })
}

// ServesVolumes reports whether a Ready volume plugin of the host serves
// driver.
func (h Host) ServesVolumes(driver string) bool {
	return slices.ContainsFunc(h.Status.VolumePlugins, func(p HostPlugin) bool { return p.Ready && slices.Contains(p.Drivers, driver) })
}

// Lease is coordination.k8s.io/v1 Lease, as far as the suite reads it.
type Lease struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		HolderIdentity       string `json:"holderIdentity"`
		LeaseDurationSeconds int32  `json:"leaseDurationSeconds"`
		RenewTime            string `json:"renewTime"`
	} `json:"spec"`
}

// ComputeCell is compute.ectobase.dev/v1alpha1 ComputeCell (central).
type ComputeCell struct {
	Metadata Meta `json:"metadata"`
	Status   struct {
		Classes []struct {
			Name        string `json:"name"`
			Allocatable int64  `json:"allocatable"`
			Allocated   int64  `json:"allocated"`
		} `json:"classes"`
		// NetworkProfiles are the sets of network plugins the cell's hosts
		// offer.
		NetworkProfiles []struct {
			Plugins []struct {
				Name string `json:"name"`
			} `json:"plugins"`
		} `json:"networkProfiles"`
		// ServingProviders are the providers that serve the cell by its own word.
		ServingProviders []ServingProvider `json:"servingProviders"`
		Conditions       []Condition       `json:"conditions"`
	} `json:"status"`
}

// ServingProvider is a provider that serves a cell: its kind and name in central.
type ServingProvider struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Allocatable is how many more Machines of class the cell reports it can
// place.
func (cc ComputeCell) Allocatable(class string) int64 {
	for _, c := range cc.Status.Classes {
		if c.Name == class {
			return c.Allocatable
		}
	}
	return 0
}

// OffersNetwork reports whether a host of the cell offers the network
// plugin.
func (cc ComputeCell) OffersNetwork(plugin string) bool {
	for _, p := range cc.Status.NetworkProfiles {
		for _, np := range p.Plugins {
			if np.Name == plugin {
				return true
			}
		}
	}
	return false
}

// Fence is runtime.ectobase.dev/v1alpha1 Fence: of a cell's run if its host was lost,
// and in central of the whole range of epochs that a lost cell had.
type Fence struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		Epoch         int64    `json:"epoch"`
		Reason        string   `json:"reason"`
		Enforcers     []string `json:"enforcers"`
		HostAddresses []string `json:"hostAddresses"`
	} `json:"spec"`
	Status struct {
		Enforcers  []EnforcerStatus `json:"enforcers"`
		Conditions []Condition      `json:"conditions"`
	} `json:"status"`
}

// EnforcerStatus is one enforcer's report on a Fence. Block is what still stands at its
// backend: Stands, EndsByItself or Lifted.
type EnforcerStatus struct {
	Name    string `json:"name"`
	Phase   string `json:"phase"`
	Block   string `json:"block"`
	Message string `json:"message"`
}

// FenceName is the name of the Fence of a Machine's instance, "<machine>.e<epoch>", which
// ends in the beginning of the Machine's UID (core's runtimev1alpha1.FenceName).
func FenceName(instance, machineUID string) string {
	return instance + "." + strings.Trim(machineUID[:min(len(machineUID), 8)], "-.")
}

// OnlyWaitsFor is nil if nobody has anything to do about f any more, and only what
// enforcer's backend ends by itself keeps it: f is Complete, its host let go of
// everything, and nothing stands at the backend of any other enforcer. Else it says what
// is different.
func (f Fence) OnlyWaitsFor(enforcer string) error {
	var errs []error
	for _, want := range []Condition{
		{Type: "Complete", Status: "True", Reason: "Enforced"},
		{Type: "HostHealthy", Status: "True", Reason: "HostLetGo"},
		{Type: "Lifted", Status: "False", Reason: "EndsByItself"},
	} {
		c := ConditionOf(f.Status.Conditions, want.Type)
		if c == nil || c.Status != want.Status || c.Reason != want.Reason {
			errs = append(errs, fmt.Errorf("%s is %+v, want %s/%s", want.Type, c, want.Status, want.Reason))
		}
	}
	if !slices.Contains(f.Spec.Enforcers, enforcer) {
		errs = append(errs, fmt.Errorf("%s is none of its enforcers %v", enforcer, f.Spec.Enforcers))
	}
	for _, name := range f.Spec.Enforcers {
		want, got := "Lifted", ""
		if name == enforcer {
			want = "EndsByItself"
		}
		for _, s := range f.Status.Enforcers {
			if s.Name == name {
				got = s.Block
			}
		}
		if got != want {
			errs = append(errs, fmt.Errorf("at %s it is %q, want %q", name, got, want))
		}
	}
	return errors.Join(errs...)
}

// Enforced reports whether every enforcer the Fence names reported
// Enforced. A Fence that names no enforcers is not Enforced: it returns
// false, so a Fence read before its spec is complete never passes.
func (f Fence) Enforced() bool {
	for _, name := range f.Spec.Enforcers {
		ok := false
		for _, s := range f.Status.Enforcers {
			if s.Name == name && s.Phase == "Enforced" {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	return len(f.Spec.Enforcers) > 0
}

// Volume is storage.ectobase.dev/v1alpha1 Volume.
type Volume struct {
	Metadata Meta `json:"metadata"`
	Status   struct {
		Phase      string      `json:"phase"`
		Conditions []Condition `json:"conditions"`
	} `json:"status"`
}

// Network is evpn.ectobase.dev/v1alpha1 Network.
type Network struct {
	Metadata Meta `json:"metadata"`
	Status   struct {
		VNI        int32       `json:"vni"`
		Conditions []Condition `json:"conditions"`
	} `json:"status"`
}

// NetworkLease is evpn.ectobase.dev/v1alpha1 NetworkLease: an interface's
// MAC and IP, kept across its Machine's epochs.
type NetworkLease struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		Network   string `json:"network"`
		MachineID string `json:"machineID"`
		Interface string `json:"interface"`
		MAC       string `json:"mac"`
		IP        string `json:"ip"`
	} `json:"spec"`
}

// Pod is a core/v1 Pod, as far as the readiness check reads it.
type Pod struct {
	Metadata Meta `json:"metadata"`
	Spec     struct {
		AutomountServiceAccountToken *bool `json:"automountServiceAccountToken"`
	} `json:"spec"`
	Status struct {
		Phase                 string            `json:"phase"`
		Conditions            []Condition       `json:"conditions"`
		ContainerStatuses     []ContainerStatus `json:"containerStatuses"`
		InitContainerStatuses []ContainerStatus `json:"initContainerStatuses"`
	} `json:"status"`
}

// ContainerStatus is a container's status in a Pod.
type ContainerStatus struct {
	Name         string `json:"name"`
	Ready        bool   `json:"ready"`
	RestartCount int32  `json:"restartCount"`
}

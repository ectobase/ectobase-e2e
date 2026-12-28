// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import "slices"

// What the opt-ins (LocalEphemeralEnv, OVNEnv) add to what every environment has. Off, nothing of them is
// built or installed.

// images are the images that e's cluster runs.
func (e *Env) images() []Image {
	out := slices.Clone(Images)
	if e.LocalEphemeral {
		out = append(out, localEphemeralImages...)
	}
	if e.OVN {
		out = append(out, ovnImages...)
	}
	return out
}

// modules are the kernel modules that e needs.
func (e *Env) modules() []string {
	out := slices.Clone(Modules)
	if e.LocalEphemeral {
		out = append(out, "loop", "xfs")
	}
	if e.OVN {
		out = append(out, "openvswitch", "geneve")
	}
	return out
}

// centralProviders are the providers registered in e's central.
func (e *Env) centralProviders() []CentralProvider {
	out := slices.Clone(CentralProviders)
	if e.LocalEphemeral {
		out = append(out, CentralProvider{KindVolumePool, LocalEphemeralPool, ResVolumePool})
	}
	if e.OVN {
		out = append(out, CentralProvider{KindNetworkPlugin, OVNPlugin, ResNetworkPlugin})
	}
	return out
}

// cellProviders are the providers that serve the cells of e directly.
func (e *Env) cellProviders() []cellProvider {
	out := slices.Clone(cellProviders)
	if e.LocalEphemeral {
		out = append(out, cellProvider{KindVolumePool, LocalEphemeralPool})
	}
	if e.OVN {
		out = append(out, cellProvider{KindNetworkPlugin, OVNPlugin})
	}
	return out
}

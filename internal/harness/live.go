// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"time"
)

// LiveMigrationEnv is the experimental opt-in: with "1", Up makes an
// environment whose providers migrate live. Off (unset, "" or "0"), the
// environment is the supported one: every move is offline.
//
// On, it sets what each component needs (values/live-*.yaml):
//   - cloud-hypervisor: disable-live-migration false, with each host's
//     migration certificate (MigrationTLS). It then advertises live
//     migration, durable cancellation and paused receive;
//   - ceph: --experimental-volume-writer-handoff;
//   - core and evpn have no switch of their own: the MachineClass, the
//     VolumeClass and the NetworkAttachmentClass evpn allow live migration
//     (manifests/central.yaml), and the providers' capabilities decide.
//
// WaitReady then fails unless every one of these took effect
// (waitLiveMigration).
const LiveMigrationEnv = "E2E_LIVE_MIGRATION"

// LiveMigrationWanted reads LiveMigrationEnv.
func LiveMigrationWanted() (bool, error) {
	switch v := os.Getenv(LiveMigrationEnv); v {
	case "", "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("%s=%q: want 1 (on) or 0 (off)", LiveMigrationEnv, v)
	}
}

// CheckLiveMigration fails when e was made with another LiveMigrationEnv
// than the caller's: a reused environment keeps the one it was made with.
func (e *Env) CheckLiveMigration() error {
	want, err := LiveMigrationWanted()
	if err == nil && want != e.LiveMigration {
		err = fmt.Errorf("the environment was made with live migration %s, but %s asks for %s", onOff(e.LiveMigration), LiveMigrationEnv, onOff(want))
	}
	return err
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// migrationSecret holds the migration certificates of a cell's hosts, in
// the cell's namespace (values/live-ch.yaml names it).
const migrationSecret = "ectobase-migration-tls"

// applyMigrationTLS issues every host's migration certificate from one CA
// and gives each cell those of its own hosts.
func applyMigrationTLS(ctx context.Context, e *Env) error {
	ips := map[string]string{}
	for _, h := range AllHosts() {
		ips[h] = e.NodeIPs[h]
	}
	files, err := MigrationTLS(ips, time.Now())
	if err != nil {
		return err
	}
	for _, c := range Cells {
		if err := e.EnsureNamespace(ctx, c.Namespace); err != nil {
			return err
		}
		if err := e.ApplySecret(ctx, c.Namespace, migrationSecret, "Opaque", migrationFiles(files, c)); err != nil {
			return err
		}
	}
	return nil
}

// migrationFiles are the CA and the certificates and keys of c's hosts.
func migrationFiles(files map[string][]byte, c *Cell) map[string][]byte {
	out := map[string][]byte{"ca.pem": files["ca.pem"]}
	for _, h := range c.Hosts {
		out[h+".pem"], out[h+"-key.pem"] = files[h+".pem"], files[h+"-key.pem"]
	}
	return out
}

// Core's Host labels and the VolumePool capability that say a provider
// takes part in live migration (core docs/deployment.md, "Live migration
// capabilities").
const (
	liveMigrationLabel      = "runtime.ectobase.dev/live-migration"
	migrationGroupLabel     = "runtime.ectobase.dev/migration-group"
	writerHandoffCapability = "writer-handoff"
)

// waitLiveMigration waits until every component reports that it migrates
// live. A component that does not support it fails Up here, with its name:
// core would otherwise move an Auto request offline without an error. The
// network provider answers per grant, so the scenario checks it.
func (e *Env) waitLiveMigration(ctx context.Context) error {
	err := Wait(ctx, 2*time.Minute, 3*time.Second, "every component to support live migration", func(ctx context.Context) (bool, error) {
		var pool VolumePoolStatus
		if err := e.Get(ctx, &pool, ResVolumePool, VolumePool); err != nil {
			return false, err
		}
		var hosts []Host
		for _, c := range Cells {
			for _, name := range c.Hosts {
				var h Host
				if err := e.CellGet(ctx, c, &h, ResHost, name); err != nil {
					return false, err
				}
				hosts = append(hosts, h)
			}
		}
		err := liveMigrationMissing(pool, hosts)
		return err == nil, err
	})
	if err != nil {
		return fmt.Errorf("%s=1: %w", LiveMigrationEnv, err)
	}
	log.Printf("ready: experimental live migration is ON: every host and the VolumePool %s support it", VolumePool)
	return nil
}

// liveMigrationMissing names what of pool and hosts does not support live
// migration, or is nil.
func liveMigrationMissing(pool VolumePoolStatus, hosts []Host) error {
	var errs []error
	if !slices.Contains(pool.Status.Capabilities, writerHandoffCapability) {
		errs = append(errs, fmt.Errorf("the VolumePool %s does not report %s (provider-ceph's --experimental-volume-writer-handoff): it has %v", pool.Metadata.Name, writerHandoffCapability, pool.Status.Capabilities))
	}
	groups := map[string]bool{}
	for _, h := range hosts {
		if h.Metadata.Labels[liveMigrationLabel] != "true" {
			errs = append(errs, fmt.Errorf("the Host %s is not labelled %s=true: its MachineRuntime lacks live migration, durable cancellation or paused receive", h.Metadata.Name, liveMigrationLabel))
		}
		groups[h.Metadata.Labels[migrationGroupLabel]] = true
	}
	if len(groups) != 1 || groups[""] {
		errs = append(errs, fmt.Errorf("the hosts are not in one migration group (%s)", migrationGroupLabel))
	}
	return errors.Join(errs...)
}

// VolumePoolStatus is storage.ectobase.dev/v1alpha1 VolumePool, as far as
// the suite reads it.
type VolumePoolStatus struct {
	Metadata Meta `json:"metadata"`
	Status   struct {
		Capabilities []string `json:"capabilities"`
	} `json:"status"`
}

// liveValues are helm's extra arguments for the release of chart name
// ("ch", "ceph") with live migration on: values/live-<name>.yaml, over
// values/<name>.yaml. Without it there are none.
func (e *Env) liveValues(name string) []string {
	if !e.LiveMigration {
		return nil
	}
	return []string{"-f", e.values("live-" + name)}
}

// modules are the kernel modules e's providers need: Modules, and dm_mod
// (a migration target's device-mapper staging) with live migration on.
func (e *Env) modules() []string {
	if !e.LiveMigration {
		return Modules
	}
	return append(slices.Clone(Modules), "dm_mod")
}

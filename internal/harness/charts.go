// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// Helm runs helm against the cluster.
func (e *Env) Helm(ctx context.Context, args ...string) (string, error) {
	return Run(ctx, "helm", append([]string{"--kubeconfig", e.Kubeconfig()}, args...)...)
}

func (e *Env) chart(name string) string  { return filepath.Join(e.Charts, name) }
func (e *Env) values(name string) string { return filepath.Join(e.Repo, "values", name+".yaml") }

// InstallCharts installs the charts as core's guide does
// (https://ectobase.dev/operate/). cert-manager issues every certificate (certmanager.go).
//
// Central, in ectobase-system and ectobase-evpn-system: core (and the operator's
// objects, the cells' ComputeCells), evpn (its controller and reflector on the infra
// worker, its agent on every host), ceph's volumeprovider, and local-ephemeral and
// OVN if the environment has them (LocalEphemeralEnv, OVNEnv). A provider's release registers its own
// identity: a hook Job makes the NetworkPlugin or VolumePool, naming the provider's
// ServiceAccount in ProvidersNamespace, which core's release makes. The Job runs once the
// release's objects exist and the provider exits until it is registered, so the
// providers' releases are not awaited, only their hooks (WaitReady waits for the rest).
// They also serve the cells directly (delegation.go).
//
// Each cell, in its namespace (Cells): its egress NetworkPolicies first
// (cellEgressPolicy, cellAgentEgressPolicy) and the Secret with which it joins central
// (joinCell), then core as a cell (cell-apiserver, a computelet per host, the cell's
// agent, the cell scheduler and the cell controller manager). Once its certificates are
// issued (cellCredentials), its hosts get cloud-hypervisor and ceph's volumeplugin, one
// Deployment for each. The cell releases are not awaited either: their pods become ready
// once the cell-apiserver answers. Last, each cell gets its CellConfiguration
// (configureCell) once its cell-apiserver is ready.
func InstallCharts(ctx context.Context, e *Env, _ *Nix) error {
	if err := installCentral(ctx, e, RandomPassword(), RandomPassword()); err != nil {
		return fmt.Errorf("central: %w", err)
	}
	for _, c := range Cells {
		if err := installCell(ctx, e, c); err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
	}
	for _, c := range Cells {
		if err := configureCell(ctx, e, c); err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
	}
	return nil
}

// installCentral installs core and the providers in central.
func installCentral(ctx context.Context, e *Env, clients, originators string) error {
	infra := e.NodeIPs[InfraNode]
	if _, err := e.Helm(ctx, "install", "ectobase", e.chart("ectobase"), "-n", SystemNamespace, "--create-namespace",
		"-f", e.values("ectobase-central"), "--set", "image.tag="+e.Tags["ectobase"], "--wait", "--timeout", "5m"); err != nil {
		return err
	}
	manifest, err := os.ReadFile(filepath.Join(e.Repo, "manifests", "central.yaml"))
	if err != nil {
		return err
	}
	// The aggregated APIs may take a moment past the release's readiness.
	if err := Wait(ctx, 2*time.Minute, 3*time.Second, "the operator's objects in central", func(ctx context.Context) (bool, error) {
		return true, e.Apply(ctx, manifest)
	}); err != nil {
		return err
	}
	if err := e.CreateCells(ctx); err != nil {
		return err
	}
	if err := e.EnsureNamespace(ctx, EvpnNamespace); err != nil {
		return err
	}
	for name, pw := range map[string]string{"e2e-bgp-clients": clients, "e2e-bgp-originators": originators} {
		if err := e.ApplySecret(ctx, EvpnNamespace, name, "Opaque", map[string][]byte{"password": []byte(pw)}); err != nil {
			return err
		}
	}
	// The controller reads the originators' password in its own namespace.
	if err := e.ApplySecret(ctx, ProvidersNamespace, "e2e-bgp-originators", "Opaque", map[string][]byte{"password": []byte(originators)}); err != nil {
		return err
	}
	if _, err := e.Helm(ctx, "install", "evpn", e.chart("evpn"), "-n", EvpnNamespace,
		"-f", e.values("evpn"), "--set", "image.tag="+e.Tags["evpn"],
		"--set-json", fmt.Sprintf("controller.flags.rr=[%q]", infra),
		"--set-json", fmt.Sprintf("rr.flags.clients=[%q]", e.Subnet),
		"--set-json", fmt.Sprintf("rr.flags.originator=[%q]", infra),
		"--set-json", fmt.Sprintf("node.flags.rr=[%q]", infra),
		"--timeout", "5m"); err != nil {
		return err
	}
	conf, err := os.ReadFile(e.CephConf())
	if err != nil {
		return err
	}
	keyring, err := os.ReadFile(e.CephKeyring())
	if err != nil {
		return err
	}
	if err := e.ApplySecret(ctx, ProvidersNamespace, "ceph-conf", "Opaque", map[string][]byte{"ceph.conf": conf}); err != nil {
		return err
	}
	if err := e.ApplySecret(ctx, ProvidersNamespace, "ceph-keyring", "Opaque", map[string][]byte{"keyring": keyring}); err != nil {
		return err
	}
	pull, err := DockerConfigJSON(RegistryAlias+":5000", RegistryUser, e.RegistryPassword)
	if err != nil {
		return err
	}
	if err := e.ApplySecret(ctx, TenantNamespace, "e2e-registry", "kubernetes.io/dockerconfigjson", map[string][]byte{".dockerconfigjson": pull}); err != nil {
		return err
	}
	if _, err := e.Helm(ctx, cephRelease(e)...); err != nil {
		return fmt.Errorf("ceph: %w", err)
	}
	if err := installLocalEphemeral(ctx, e); err != nil {
		return fmt.Errorf("local-ephemeral: %w", err)
	}
	if err := installOVN(ctx, e); err != nil {
		return fmt.Errorf("ovn: %w", err)
	}
	return nil
}

// installCell installs cell c's releases into its namespace, behind its
// egress NetworkPolicy.
func installCell(ctx context.Context, e *Env, c *Cell) error {
	if err := e.EnsureNamespace(ctx, c.Namespace); err != nil {
		return err
	}
	policy, err := cellEgressPolicy(c, e.CentralIP, e.NodeIPs, false)
	if err != nil {
		return err
	}
	agents, err := cellAgentEgressPolicy(c, e.NodeIPs)
	if err != nil {
		return err
	}
	for _, p := range [][]byte{policy, agents} {
		if err := e.Apply(ctx, p); err != nil {
			return fmt.Errorf("its egress NetworkPolicies: %w", err)
		}
	}
	if err := joinCell(ctx, e, c); err != nil {
		return fmt.Errorf("joining central: %w", err)
	}
	if _, err := e.Helm(ctx, cellRelease(e, c)...); err != nil {
		return err
	}
	if err := cellCredentials(ctx, e, c); err != nil {
		return fmt.Errorf("its certificates: %w", err)
	}
	for _, args := range hostReleases(e, c) {
		if _, err := e.Helm(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

// cellRelease are helm's arguments for core as cell c. Each host is on its own node,
// with its node IP as its only storage address (the address its Fence cuts off).
func cellRelease(e *Env, c *Cell) []string {
	var hosts []map[string]any
	for _, h := range c.Hosts {
		hosts = append(hosts, map[string]any{"name": h, "node": h, "storageAddresses": []string{e.NodeIPs[h]}})
	}
	b, _ := json.Marshal(hosts) // of strings: cannot fail
	return []string{"install", "ectobase", e.chart("ectobase"), "-n", c.Namespace,
		"-f", e.values("ectobase-cell"), "--set", "image.tag=" + e.Tags["ectobase"],
		"--set", "cell.name=" + c.Name,
		"--set", "cell.service.nodePort=" + strconv.Itoa(c.NodePort),
		"--set", "cell.server=" + e.CellServer(c),
		"--set-json", "cell.hosts=" + string(b), "--set-json", fmt.Sprintf(`computelet.nodeSelector={%q:"true",%q:%q}`, HostLabel, CellLabel, c.Name)}
}

// hostReleases are helm's arguments for what else runs on cell c's hosts:
// cloud-hypervisor, ceph's volumeplugin, and OVN if e has it. The volumeplugin signs with the host's certificate that it
// let go of a volume, so that the volume leaves the host without a Fence
// (https://ectobase.dev/operate/certificates/#release-statements). Its chart wants the
// certificates to be there.
func hostReleases(e *Env, c *Cell) [][]string {
	releases := [][]string{
		slices.Concat([]string{"install", "ch", e.chart("ch"), "-n", c.Namespace,
			"-f", e.values("ch"), "--set", "image.tag=" + e.Tags["ch"],
			"--set-json", "machineruntime.hosts=" + chartHosts(c.Hosts)}, e.liveValues("ch"), e.localEphemeralValues()),
		{"install", "ceph-hosts", e.chart("ceph"), "-n", c.Namespace,
			"-f", e.values("ceph-hosts"), "--set", "image.tag=" + e.Tags["ceph"],
			"--set-json", "volumeplugin.hosts=" + chartHosts(c.Hosts)},
	}
	if e.OVN {
		releases = append(releases, ovnCellRelease(e, c))
	}
	return releases
}

// The cell's CellConfiguration local, which its installer creates as the
// cell admin (https://ectobase.dev/operate/cell/#the-cells-configuration): without
// it the cell agent binds nothing and reports no health, and the cell
// controller manager marks no host Lost. hostGracePeriod is how long a
// Host's Lease may lapse before the hostwatch marks it Lost: HostLoss waits
// 5 minutes for that (the Lease's 40 s plus this).
const (
	CellConfigurationName = "local"
	cellHostGracePeriod   = 2 * time.Minute
	cellMaxClockSkew      = 2 * time.Second
)

// cellConfigurationManifest is the CellConfiguration configureCell applies.
func cellConfigurationManifest() []byte {
	return fmt.Appendf(nil, `apiVersion: runtime.ectobase.dev/v1alpha1
kind: CellConfiguration
metadata:
  name: %s
spec:
  hostGracePeriod: %s
  maxClockSkew: %s
`, CellConfigurationName, cellHostGracePeriod, cellMaxClockSkew)
}

// configureCell creates cell c's CellConfiguration through its
// cell-apiserver as the cell admin, once the cell-apiserver answers its
// authenticated /readyz.
func configureCell(ctx context.Context, e *Env, c *Cell) error {
	start := time.Now()
	if err := Wait(ctx, 5*time.Minute, 3*time.Second, c.Name+" cell-apiserver /readyz", func(ctx context.Context) (bool, error) {
		_, err := e.CellKubectl(ctx, c, "get", "--raw", "/readyz")
		return err == nil, err
	}); err != nil {
		return err
	}
	if err := e.CellApply(ctx, c, cellConfigurationManifest()); err != nil {
		return fmt.Errorf("the CellConfiguration %s: %w", CellConfigurationName, err)
	}
	log.Printf("%s: CellConfiguration %s created (after %s)", c.Name, CellConfigurationName, time.Since(start).Round(time.Second))
	return nil
}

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
	"strconv"
	"time"
)

// Helm runs helm against the cluster.
func (e *Env) Helm(ctx context.Context, args ...string) (string, error) {
	return Run(ctx, "helm", append([]string{"--kubeconfig", e.Kubeconfig()}, args...)...)
}

func (e *Env) chart(name string) string  { return filepath.Join(e.Charts, name) }
func (e *Env) values(name string) string { return filepath.Join(e.Repo, "values", name+".yaml") }

// InstallCharts installs the charts. Central, in ectobase-system,
// ectobase-evpn-system and ectobase-bridge-system: core (and the operator's
// objects, the cells' ComputeCells), evpn (its controller and reflector on
// the infra worker, its agent on every host), bridge (its controller), and,
// once the cells' certificates are issued, ceph (its volumeprovider, and its
// volumeplugin on every host; installCeph). A provider's
// release registers its own identity: a hook Job makes the NetworkPlugin or
// VolumePool, naming the provider's ServiceAccount in ProvidersNamespace,
// which core's release makes. The Job runs once the release's objects exist
// and the provider exits until it is registered, so the providers' releases
// are not awaited, only their hooks (WaitReady waits for the rest). With delegation
// on, evpn and ceph serve the cells directly too (DelegationEnv). The Secrets are
// filled here, as by an operator with a PKI of their own: no cert-manager runs.
//
// Each cell, in its namespace (Cells): its egress NetworkPolicies first
// (cellEgressPolicy, brokerEgressPolicy), then core as a cell (cell-apiserver, a
// computelet per host, the cell's broker, the cell scheduler and
// the cell controller manager, each under its own certificate; cellSecrets
// makes their Secrets, joinCell the broker's for central), and
// on the cell's hosts cloud-hypervisor, one Deployment for each,
// and the bridge provider's agent. The cell releases are not awaited
// either: their pods become ready once the cell-apiserver answers. Last,
// each cell gets its CellConfiguration (configureCell) once its
// cell-apiserver is ready.
func InstallCharts(ctx context.Context, e *Env, _ *Nix) error {
	pkis := map[*Cell]map[string][]byte{}
	for _, c := range Cells {
		files, err := cellPKI(e, c)
		if err != nil {
			return fmt.Errorf("the certificates of %s: %w", c.Name, err)
		}
		pkis[c] = files
	}
	clients, originators := RandomPassword(), RandomPassword()
	if err := installCentral(ctx, e, clients, originators); err != nil {
		return fmt.Errorf("central: %w", err)
	}
	for _, c := range Cells {
		if err := releaseSecrets(ctx, e, c, pkis[c]); err != nil {
			return fmt.Errorf("the certificates of %s: %w", c.Name, err)
		}
	}
	if err := installCeph(ctx, e); err != nil {
		return fmt.Errorf("ceph: %w", err)
	}
	for _, c := range Cells {
		if err := installCell(ctx, e, c, pkis[c]); err != nil {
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

// installCentral installs core and the providers in central, but for ceph. The
// providers' CA and certificates for the cells come first (providerSecrets).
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
	if err := providerSecrets(ctx, e); err != nil {
		return fmt.Errorf("the providers' certificates: %w", err)
	}
	if e.Delegation {
		if err := createDelegatedClass(ctx, e); err != nil {
			return fmt.Errorf("delegation: %w", err)
		}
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
	if _, err := e.Helm(ctx, append([]string{"install", "evpn", e.chart("evpn"), "-n", EvpnNamespace,
		"-f", e.values("evpn"), "--set", "image.tag=" + e.Tags["evpn"],
		"--set-json", fmt.Sprintf("controller.flags.rr=[%q]", infra),
		"--set-json", fmt.Sprintf("rr.flags.clients=[%q]", e.Subnet),
		"--set-json", fmt.Sprintf("rr.flags.originator=[%q]", infra),
		"--set-json", fmt.Sprintf("node.flags.rr=[%q]", infra),
		"--timeout", "5m"}, e.delegationValues("controller.enableDelegation")...)...); err != nil {
		return err
	}
	if _, err := e.Helm(ctx, "install", "bridge", e.chart("bridge"), "-n", BridgeNamespace, "--create-namespace",
		"-f", e.values("bridge"), "--set", "image.tag="+e.Tags["bridge"], "--set", "node.enabled=false", "--timeout", "5m"); err != nil {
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
	return e.ApplySecret(ctx, TenantNamespace, "e2e-registry", "kubernetes.io/dockerconfigjson", map[string][]byte{".dockerconfigjson": pull})
}

// installCell installs cell c's releases into its namespace, behind its
// egress NetworkPolicy, with its certificates (pki, from cellPKI).
func installCell(ctx context.Context, e *Env, c *Cell, pki map[string][]byte) error {
	if err := e.EnsureNamespace(ctx, c.Namespace); err != nil {
		return err
	}
	policy, err := cellEgressPolicy(c, e.CentralIP, e.NodeIPs, false)
	if err != nil {
		return err
	}
	brokers, err := brokerEgressPolicy(c, e.NodeIPs)
	if err != nil {
		return err
	}
	for _, p := range [][]byte{policy, brokers} {
		if err := e.Apply(ctx, p); err != nil {
			return fmt.Errorf("its egress NetworkPolicies: %w", err)
		}
	}
	if err := joinCell(ctx, e, c); err != nil {
		return fmt.Errorf("joining central: %w", err)
	}
	hosts, err := cellSecrets(ctx, e, c, pki)
	if err != nil {
		return err
	}
	for _, args := range cellReleases(e, c, hosts) {
		if _, err := e.Helm(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

// cellReleases are helm's arguments for cell c's releases: core as the
// cell, and cloud-hypervisor and the bridge provider's agent on the cell's
// hosts. hosts is core's
// cell.hosts as JSON (cellSecrets).
func cellReleases(e *Env, c *Cell, hosts string) [][]string {
	onCell := fmt.Sprintf(`{%q:"true",%q:%q}`, HostLabel, CellLabel, c.Name)
	return [][]string{
		{"install", "ectobase", e.chart("ectobase"), "-n", c.Namespace,
			"-f", e.values("ectobase-cell"), "--set", "image.tag=" + e.Tags["ectobase"],
			"--set", "cell.name=" + c.Name,
			"--set", "cell.service.nodePort=" + strconv.Itoa(c.NodePort),
			"--set", "cell.server=" + e.CellServer(c),
			"--set-json", "cell.hosts=" + hosts, "--set-json", "computelet.nodeSelector=" + onCell},
		append([]string{"install", "ch", e.chart("ch"), "-n", c.Namespace,
			"-f", e.values("ch"), "--set", "image.tag=" + e.Tags["ch"],
			"--set-json", "machineruntime.hosts=" + chartHosts(c.Hosts)}, e.liveValues("ch")...),
		{"install", "bridge", e.chart("bridge"), "-n", c.Namespace, "--skip-crds",
			"-f", e.values("bridge"), "--set", "image.tag=" + e.Tags["bridge"],
			"--set", "controller.enabled=false", "--set-json", "node.nodeSelector=" + onCell},
	}
}

// cellPKI issues cell c's PKI (CellPKI): the serving certificate for the
// infra node's IP, the cell's endpoint; each host's certificate for its node
// IP, its only storage address.
func cellPKI(e *Env, c *Cell) (map[string][]byte, error) {
	storage := map[string][]string{}
	for _, h := range c.Hosts {
		storage[h] = []string{e.NodeIPs[h]}
	}
	return CellPKI(storage, []string{e.NodeIPs[InfraNode]}, time.Now())
}

// cellSecrets makes, in cell c's namespace and from its PKI (files), the
// Secrets the chart's cell mode mounts: ectobase-cell-tls (serving),
// ectobase-cell-broker, ectobase-cell-scheduler,
// ectobase-cell-controller-manager and one ectobase-hypervisor-<host> per
// host, each with ca.crt; with live migration on, also the
// ectobase-migration-<host> of cloud-hypervisor's. The chart's names are fixed: the namespace
// scopes them to the cell. It writes the cell-admin's and every host's
// kubeconfig into the state directory, and returns the chart's cell.hosts
// as JSON: each host on its own node, with its node IP as its only storage
// address (the address its Fence cuts off).
func cellSecrets(ctx context.Context, e *Env, c *Cell, files map[string][]byte) (string, error) {
	var hosts []map[string]any
	for _, h := range c.Hosts {
		hosts = append(hosts, map[string]any{"name": h, "node": h, "storageAddresses": []string{e.NodeIPs[h]}})
	}
	secrets := map[string]string{"ectobase-cell-tls": "serving", "ectobase-cell-broker": "broker",
		"ectobase-cell-scheduler": "scheduler", "ectobase-cell-controller-manager": "controller-manager"}
	for _, h := range c.Hosts {
		secrets["ectobase-hypervisor-"+h] = "hypervisor-" + h
		if e.LiveMigration {
			secrets["ectobase-migration-"+h] = "migration-" + h
		}
	}
	for name, who := range secrets {
		data := tlsFiles(files, who)
		data["ca.crt"] = files["ca.crt"]
		if err := e.ApplySecret(ctx, c.Namespace, name, "Opaque", data); err != nil {
			return "", err
		}
	}
	kubeconfigs := map[string]string{e.CellAdminKubeconfig(c): "admin"}
	for _, h := range c.Hosts {
		kubeconfigs[e.HypervisorKubeconfig(h)] = "hypervisor-" + h
	}
	for path, who := range kubeconfigs {
		if err := os.WriteFile(path, CellKubeconfig(e.CellServer(c), files, who), 0o600); err != nil {
			return "", err
		}
	}
	b, err := json.Marshal(hosts)
	return string(b), err
}

// The cell's CellConfiguration local, which its installer creates as the
// cell admin (cell-controllers spec §5.5; core docs/deployment.md): without
// it the broker binds nothing and reports no health, and the cell
// controller manager marks no host Lost. hostGracePeriod is how long a
// Host's Lease may lapse before the hostwatch marks it Lost: HostLoss waits
// 5 minutes for that (the Lease's 40 s plus this).
const (
	CellConfigurationName = "local"
	cellHostGracePeriod   = 2 * time.Minute
	cellMaxClockSkew      = 2 * time.Second
	cellActivationMargin  = 10 * time.Second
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
  activationMargin: %s
`, CellConfigurationName, cellHostGracePeriod, cellMaxClockSkew, cellActivationMargin)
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

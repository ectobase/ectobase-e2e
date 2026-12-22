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

// InstallCharts installs the four charts. Central, in ectobase-system and
// ectobase-evpn-system: core (and the operator's objects, the cells'
// ComputeCells), evpn (its controller and reflector on the infra worker,
// its agent on every host), ceph (its volumeprovider, and its
// volumeplugin on every host). Each cell, in its namespace (Cells):
// its egress NetworkPolicy first (cellEgressPolicy), then core as a cell
// (cell-apiserver, a computelet per host, the cell's broker with its
// credential agent, the cell scheduler and the cell controller manager,
// each under its own certificate; cellSecrets issues them,
// cellCentralSecrets gives the broker its way to central) and
// cloud-hypervisor on the cell's hosts, with their migration certificates
// only. The cell releases are not awaited: their pods become ready once
// the hosts' providers answer one another (WaitReady). Last, each cell
// gets its CellConfiguration (configureCell) once its cell-apiserver is
// ready.
func InstallCharts(ctx context.Context, e *Env, _ *Nix) error {
	clients, originators := RandomPassword(), RandomPassword()
	if err := installCentral(ctx, e, clients, originators); err != nil {
		return fmt.Errorf("central: %w", err)
	}
	if e.LiveMigration {
		if err := applyMigrationTLS(ctx, e); err != nil {
			return fmt.Errorf("the migration certificates: %w", err)
		}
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
	for _, ns := range []string{EvpnNamespace, ProvidersNamespace} {
		if err := e.EnsureNamespace(ctx, ns); err != nil {
			return err
		}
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
	if err := e.registerProvider(ctx, EvpnIdentity, "evpn", EvpnNamespace, func(uid string) []byte {
		return networkPluginManifest(NetworkPlugin, EvpnIdentity, uid)
	}); err != nil {
		return fmt.Errorf("the NetworkPlugin %s: %w", NetworkPlugin, err)
	}
	if _, err := e.Helm(ctx, "install", "evpn", e.chart("evpn"), "-n", EvpnNamespace,
		"-f", e.values("evpn"), "--set", "image.tag="+e.Tags["evpn"],
		"--set-json", fmt.Sprintf("controller.flags.rr=[%q]", infra),
		"--set-json", fmt.Sprintf("rr.flags.clients=[%q]", e.Subnet),
		"--set-json", fmt.Sprintf("rr.flags.originator=[%q]", infra),
		"--set-json", fmt.Sprintf("node.flags.rr=[%q]", infra),
		"--wait", "--timeout", "5m"); err != nil {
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
	if err := e.registerProvider(ctx, CephIdentity, "ceph", SystemNamespace, func(uid string) []byte {
		return volumePoolManifest(VolumePool, CephIdentity, uid)
	}); err != nil {
		return fmt.Errorf("the VolumePool %s: %w", VolumePool, err)
	}
	pull, err := DockerConfigJSON(RegistryAlias+":5000", RegistryUser, e.RegistryPassword)
	if err != nil {
		return err
	}
	if err := e.ApplySecret(ctx, TenantNamespace, "e2e-registry", "kubernetes.io/dockerconfigjson", map[string][]byte{".dockerconfigjson": pull}); err != nil {
		return err
	}
	_, err = e.Helm(ctx, append([]string{"install", "ceph", e.chart("ceph"), "-n", SystemNamespace,
		"-f", e.values("ceph"), "--set", "image.tag=" + e.Tags["ceph"], "--wait", "--timeout", "5m"}, e.liveValues("ceph")...)...)
	return err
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
	if err := e.Apply(ctx, policy); err != nil {
		return fmt.Errorf("its egress NetworkPolicy: %w", err)
	}
	if err := cellCentralSecrets(ctx, e, c); err != nil {
		return err
	}
	hosts, err := cellSecrets(ctx, e, c)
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

// registerProvider registers a central provider's identity before its
// release starts the provider, as an operator does (core
// docs/deployment.md, "Provider identities"): it creates the provider's
// ServiceAccount sa in ProvidersNamespace, marked as the release's
// (release in namespace ns) so that the chart's install adopts it, then
// applies manifest(its UID), the VolumePool or NetworkPlugin naming it by
// name and UID. The provider exits while its registration is missing.
func (e *Env) registerProvider(ctx context.Context, sa, release, ns string, manifest func(uid string) []byte) error {
	if err := e.Apply(ctx, fmt.Appendf(nil, `apiVersion: v1
kind: ServiceAccount
metadata:
  name: %s
  namespace: %s
  labels:
    app.kubernetes.io/managed-by: Helm
  annotations:
    meta.helm.sh/release-name: %s
    meta.helm.sh/release-namespace: %s
`, sa, ProvidersNamespace, release, ns)); err != nil {
		return fmt.Errorf("the ServiceAccount %s/%s: %w", ProvidersNamespace, sa, err)
	}
	var o Object
	if err := e.Get(ctx, &o, "-n", ProvidersNamespace, "serviceaccount", sa); err != nil {
		return err
	}
	if o.Metadata.UID == "" {
		return fmt.Errorf("the ServiceAccount %s/%s has no UID", ProvidersNamespace, sa)
	}
	return e.Apply(ctx, manifest(o.Metadata.UID))
}

// volumePoolManifest is the VolumePool pool, which registers the
// ServiceAccount sa of UID uid as its provider. It has no hostReadiness:
// no provider implements AssessHosts yet.
func volumePoolManifest(pool, sa, uid string) []byte {
	return fmt.Appendf(nil, `apiVersion: storage.ectobase.dev/v1alpha1
kind: VolumePool
metadata:
  name: %s
spec:
  identityRef:
    name: %s
    uid: %s
`, pool, sa, uid)
}

// networkPluginManifest is the NetworkPlugin plugin, which registers the
// ServiceAccount sa of UID uid as its provider.
func networkPluginManifest(plugin, sa, uid string) []byte {
	return fmt.Appendf(nil, `apiVersion: networking.ectobase.dev/v1alpha1
kind: NetworkPlugin
metadata:
  name: %s
spec:
  identityRef:
    name: %s
    uid: %s
`, plugin, sa, uid)
}

// cellReleases are helm's arguments for cell c's releases: core as the
// cell, and cloud-hypervisor on the cell's hosts. hosts is the chart's
// cell.hosts as JSON (cellSecrets).
func cellReleases(e *Env, c *Cell, hosts string) [][]string {
	onCell := fmt.Sprintf(`{%q:"true",%q:%q}`, HostLabel, CellLabel, c.Name)
	return [][]string{
		{"install", "ectobase", e.chart("ectobase"), "-n", c.Namespace,
			"-f", e.values("ectobase-cell"), "--set", "image.tag=" + e.Tags["ectobase"],
			"--set", "cell.name=" + c.Name,
			"--set", "cell.service.nodePort=" + strconv.Itoa(c.NodePort),
			"--set", "cell.server=" + e.CellServer(c), "--set", "cell.central.server=" + CentralServer,
			"--set-json", "cell.hosts=" + hosts, "--set-json", "computelet.nodeSelector=" + onCell},
		append([]string{"install", "ch", e.chart("ch"), "-n", c.Namespace,
			"-f", e.values("ch"), "--set", "image.tag=" + e.Tags["ch"],
			"--set-json", "machineruntime.nodeSelector=" + onCell}, e.liveValues("ch")...),
	}
}

// cellSecrets issues cell c's PKI (CellPKI: the serving certificate for
// the infra node's IP, the cell's endpoint; each host's certificate for
// its node IP, its storage address) and makes, in c's namespace, the
// Secrets the chart's cell mode mounts: ectobase-cell-tls (serving),
// ectobase-cell-broker, ectobase-cell-scheduler,
// ectobase-cell-controller-manager and one ectobase-hypervisor-<host> per
// host, each with ca.crt. The chart's names are fixed: the namespace
// scopes them to the cell. It writes the cell-admin's and every host's
// kubeconfig into the state directory, and returns the chart's cell.hosts
// as JSON: each host on its own node, with its node IP as its only storage
// address (the address its Fence cuts off).
func cellSecrets(ctx context.Context, e *Env, c *Cell) (string, error) {
	storage := map[string][]string{}
	var hosts []map[string]any
	for _, h := range c.Hosts {
		storage[h] = []string{e.NodeIPs[h]}
		hosts = append(hosts, map[string]any{"name": h, "node": h, "storageAddresses": storage[h]})
	}
	files, err := CellPKI(storage, []string{e.NodeIPs[InfraNode]}, time.Now())
	if err != nil {
		return "", err
	}
	secrets := map[string]string{"ectobase-cell-tls": "serving", "ectobase-cell-broker": "broker",
		"ectobase-cell-scheduler": "scheduler", "ectobase-cell-controller-manager": "controller-manager"}
	for _, h := range c.Hosts {
		secrets["ectobase-hypervisor-"+h] = "hypervisor-" + h
	}
	for name, who := range secrets {
		if err := e.ApplySecret(ctx, c.Namespace, name, "Opaque", map[string][]byte{
			"tls.crt": files[who+".crt"], "tls.key": files[who+".key"], "ca.crt": files["ca.crt"],
		}); err != nil {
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
// 5 minutes for that (the Lease's 40 s plus this). The quarantine keeps the
// lost host from placement for the rest of the run.
const (
	CellConfigurationName  = "local"
	cellHostGracePeriod    = 2 * time.Minute
	cellLostHostQuarantine = 3 * time.Hour
	cellMaxClockSkew       = 2 * time.Second
	cellActivationMargin   = 10 * time.Second
)

// cellConfigurationManifest is the CellConfiguration configureCell applies.
func cellConfigurationManifest() []byte {
	return fmt.Appendf(nil, `apiVersion: runtime.ectobase.dev/v1alpha1
kind: CellConfiguration
metadata:
  name: %s
spec:
  lostHostQuarantine: %s
  hostGracePeriod: %s
  maxClockSkew: %s
  activationMargin: %s
`, CellConfigurationName, cellLostHostQuarantine, cellHostGracePeriod, cellMaxClockSkew, cellActivationMargin)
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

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
	"time"
)

// Helm runs helm against cluster.
func (e *Env) Helm(ctx context.Context, cluster string, args ...string) (string, error) {
	return Run(ctx, "helm", append([]string{"--kubeconfig", e.Kubeconfig(cluster)}, args...)...)
}

func (e *Env) chart(name string) string  { return filepath.Join(e.Charts, name) }
func (e *Env) values(name string) string { return filepath.Join(e.Repo, "values", name+".yaml") }

// InstallCharts installs the four charts. In central: core (and the
// operator's objects, the pools' ComputeCells and MachinePools), evpn's
// controller and reflector, ceph's volumeprovider. In each pool cluster:
// core as a cell (cell-apiserver, a computelet per host, the cell's broker
// with its credential agent, the cell scheduler and the cell controller
// manager, each under its own certificate; cellSecrets issues them,
// cellCentralSecrets gives the broker its way to central), evpn's agent,
// ceph's volumeplugin, cloud-hypervisor. The pool releases are not
// awaited: their pods become ready once the hosts' providers answer one
// another (WaitReady). Last, each cell gets its CellConfiguration
// (configureCell) once its cell-apiserver is ready.
func InstallCharts(ctx context.Context, e *Env, _ *Nix) error {
	central := e.NodeIPs[ControlPlane(CentralCluster)]
	clients, originators := RandomPassword(), RandomPassword()
	if err := installCentral(ctx, e, central, clients, originators); err != nil {
		return fmt.Errorf("%s: %w", CentralCluster, err)
	}
	internal, err := Run(ctx, "kind", "get", "kubeconfig", "--internal", "--name", CentralCluster)
	if err != nil {
		return err
	}
	centralServer, err := InternalServer(internal)
	if err != nil {
		return err
	}
	hosts := map[string]string{}
	for _, w := range AllWorkers() {
		hosts[w] = e.NodeIPs[w]
	}
	pki, err := MigrationTLS(hosts, time.Now())
	if err != nil {
		return err
	}
	for _, c := range PoolClusters {
		if err := installPool(ctx, e, c, central, centralServer, clients, originators, pki); err != nil {
			return fmt.Errorf("%s: %w", c, err)
		}
	}
	for _, c := range PoolClusters {
		if err := configureCell(ctx, e, c); err != nil {
			return fmt.Errorf("%s: %w", c, err)
		}
	}
	return nil
}

func installCentral(ctx context.Context, e *Env, central, clients, originators string) error {
	c := CentralCluster
	if _, err := e.Helm(ctx, c, "install", "ectobase", e.chart("ectobase"), "-n", SystemNamespace, "--create-namespace",
		"-f", e.values("ectobase-central"), "--set", "image.tag="+e.Tags["ectobase"], "--wait", "--timeout", "5m"); err != nil {
		return err
	}
	manifest, err := os.ReadFile(filepath.Join(e.Repo, "manifests", "central.yaml"))
	if err != nil {
		return err
	}
	// The aggregated APIs may take a moment past the release's readiness.
	if err := Wait(ctx, 2*time.Minute, 3*time.Second, "the operator's objects in central", func(ctx context.Context) (bool, error) {
		return true, e.Apply(ctx, c, manifest)
	}); err != nil {
		return err
	}
	if err := e.CreateCells(ctx); err != nil {
		return err
	}
	if err := e.EnsureNamespace(ctx, c, EvpnNamespace); err != nil {
		return err
	}
	if err := bgpSecrets(ctx, e, c, bgpSecretsOf(c, clients, originators)); err != nil {
		return err
	}
	if _, err := e.Helm(ctx, c, "install", "evpn", e.chart("evpn"), "-n", EvpnNamespace,
		"-f", e.values("evpn-central"), "--set", "image.tag="+e.Tags["evpn"],
		"--set-json", fmt.Sprintf("controller.flags.rr=[%q]", central),
		"--set-json", fmt.Sprintf("rr.flags.clients=[%q]", e.Subnet),
		"--set-json", fmt.Sprintf("rr.flags.originator=[%q]", central),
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
	if err := e.ApplySecret(ctx, c, SystemNamespace, "ceph-conf", "Opaque", map[string][]byte{"ceph.conf": conf}); err != nil {
		return err
	}
	if err := e.ApplySecret(ctx, c, SystemNamespace, "ceph-keyring", "Opaque", map[string][]byte{"keyring": keyring}); err != nil {
		return err
	}
	pull, err := DockerConfigJSON(RegistryAlias+":5000", RegistryUser, e.RegistryPassword)
	if err != nil {
		return err
	}
	if err := e.ApplySecret(ctx, c, TenantNamespace, "e2e-registry", "kubernetes.io/dockerconfigjson", map[string][]byte{".dockerconfigjson": pull}); err != nil {
		return err
	}
	_, err = e.Helm(ctx, c, "install", "ceph", e.chart("ceph"), "-n", SystemNamespace,
		"-f", e.values("ceph-central"), "--set", "image.tag="+e.Tags["ceph"], "--wait", "--timeout", "5m")
	return err
}

// installPool installs pool cluster c's releases; central is central's node
// IP (the evpn reflector), centralServer central's kube-apiserver URL as
// the cell's broker reaches it.
func installPool(ctx context.Context, e *Env, c, central, centralServer, clients, originators string, pki map[string][]byte) error {
	if err := e.EnsureNamespace(ctx, c, SystemNamespace); err != nil {
		return err
	}
	if err := cellCentralSecrets(ctx, e, c); err != nil {
		return err
	}
	migration := map[string][]byte{"ca.pem": pki["ca.pem"]}
	for _, w := range Workers(c) {
		migration[w+".pem"] = pki[w+".pem"]
		migration[w+"-key.pem"] = pki[w+"-key.pem"]
	}
	if err := e.ApplySecret(ctx, c, SystemNamespace, "ectobase-migration-tls", "Opaque", migration); err != nil {
		return err
	}
	hosts, err := cellSecrets(ctx, e, c)
	if err != nil {
		return err
	}
	if err := e.EnsureNamespace(ctx, c, EvpnNamespace); err != nil {
		return err
	}
	if err := bgpSecrets(ctx, e, c, bgpSecretsOf(c, clients, originators)); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"install", "ectobase", e.chart("ectobase"), "-n", SystemNamespace,
			"-f", e.values("ectobase-pool"), "-f", e.values("ectobase-" + Pool(c)), "--set", "image.tag=" + e.Tags["ectobase"],
			"--set", "cell.server=" + e.CellServer(c), "--set", "cell.central.server=" + centralServer,
			"--set-json", "cell.hosts=" + hosts},
		{"install", "evpn", e.chart("evpn"), "-n", EvpnNamespace, "--skip-crds",
			"-f", e.values("evpn-pool"), "--set", "image.tag=" + e.Tags["evpn"], "--set-json", fmt.Sprintf("node.flags.rr=[%q]", central)},
		{"install", "ceph", e.chart("ceph"), "-n", SystemNamespace,
			"-f", e.values("ceph-pool"), "--set", "image.tag=" + e.Tags["ceph"]},
		{"install", "ch", e.chart("ch"), "-n", SystemNamespace,
			"-f", e.values("ch-pool"), "--set", "image.tag=" + e.Tags["ch"]},
	} {
		if _, err := e.Helm(ctx, c, args...); err != nil {
			return err
		}
	}
	return nil
}

// cellSecrets issues pool cluster c's cell PKI (CellPKI: the serving
// certificate for the control-plane node's IP, the cell's endpoint; each
// worker's certificate for its node IP, its storage address) and makes the
// Secrets the chart's cell mode mounts: ectobase-cell-tls (serving),
// ectobase-cell-broker, ectobase-cell-scheduler,
// ectobase-cell-controller-manager and one ectobase-hypervisor-<worker> per
// worker,
// each with ca.crt. It writes the cell-admin's and every host's kubeconfig
// into the state directory, and returns the chart's cell.hosts as JSON:
// each worker is a host on its own node, with its node IP as its only
// storage address (the address its Fence cuts off).
func cellSecrets(ctx context.Context, e *Env, c string) (string, error) {
	storage := map[string][]string{}
	var hosts []map[string]any
	for _, w := range Workers(c) {
		storage[w] = []string{e.NodeIPs[w]}
		hosts = append(hosts, map[string]any{"name": w, "node": w, "storageAddresses": storage[w]})
	}
	files, err := CellPKI(storage, []string{e.NodeIPs[ControlPlane(c)]}, time.Now())
	if err != nil {
		return "", err
	}
	secrets := map[string]string{"ectobase-cell-tls": "serving", "ectobase-cell-broker": "broker",
		"ectobase-cell-scheduler": "scheduler", "ectobase-cell-controller-manager": "controller-manager"}
	for _, w := range Workers(c) {
		secrets["ectobase-hypervisor-"+w] = "hypervisor-" + w
	}
	for name, who := range secrets {
		if err := e.ApplySecret(ctx, c, SystemNamespace, name, "Opaque", map[string][]byte{
			"tls.crt": files[who+".crt"], "tls.key": files[who+".key"], "ca.crt": files["ca.crt"],
		}); err != nil {
			return "", err
		}
	}
	kubeconfigs := map[string]string{e.CellAdminKubeconfig(c): "admin"}
	for _, w := range Workers(c) {
		kubeconfigs[e.HypervisorKubeconfig(c, w)] = "hypervisor-" + w
	}
	for path, who := range kubeconfigs {
		if err := os.WriteFile(path, CellKubeconfig(e.CellServer(c), files, who), 0o600); err != nil {
			return "", err
		}
	}
	b, err := json.Marshal(hosts)
	return string(b), err
}

// bgpSecretsOf are the evpn chart's existingSecrets that cluster c gets,
// by name, with their passwords (the same in every cluster): central's
// controller and reflector get the clients' and the originators'
// passwords, a pool cluster's agents only the clients' (evpn's trust
// model: the agents never get the originators' password). The pool
// values still name both Secrets (the chart wants both names or
// neither), but a pool release mounts only the clients' one.
func bgpSecretsOf(c, clients, originators string) map[string]string {
	if c == CentralCluster {
		return map[string]string{"e2e-bgp-clients": clients, "e2e-bgp-originators": originators}
	}
	return map[string]string{"e2e-bgp-clients": clients}
}

// bgpSecrets makes secrets (name to password, key "password") in c's
// evpn namespace.
func bgpSecrets(ctx context.Context, e *Env, c string, secrets map[string]string) error {
	for name, pw := range secrets {
		if err := e.ApplySecret(ctx, c, EvpnNamespace, name, "Opaque", map[string][]byte{"password": []byte(pw)}); err != nil {
			return err
		}
	}
	return nil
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

// configureCell creates pool cluster c's CellConfiguration through its
// cell-apiserver as the cell admin, once the cell-apiserver answers its
// authenticated /readyz.
func configureCell(ctx context.Context, e *Env, c string) error {
	start := time.Now()
	if err := Wait(ctx, 5*time.Minute, 3*time.Second, c+" cell-apiserver /readyz", func(ctx context.Context) (bool, error) {
		_, err := e.CellKubectl(ctx, c, "get", "--raw", "/readyz")
		return err == nil, err
	}); err != nil {
		return err
	}
	if err := e.CellApply(ctx, c, cellConfigurationManifest()); err != nil {
		return fmt.Errorf("the CellConfiguration %s: %w", CellConfigurationName, err)
	}
	log.Printf("%s: CellConfiguration %s created (after %s)", c, CellConfigurationName, time.Since(start).Round(time.Second))
	return nil
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Helm runs helm against cluster.
func (e *Env) Helm(ctx context.Context, cluster string, args ...string) (string, error) {
	return Run(ctx, "helm", append([]string{"--kubeconfig", e.Kubeconfig(cluster)}, args...)...)
}

func (e *Env) chart(name string) string  { return filepath.Join(e.Charts, name) }
func (e *Env) values(name string) string { return filepath.Join(e.Repo, "values", name+".yaml") }

// InstallCharts installs the four charts. In central: core (and the
// operator's objects), evpn's controller and reflector, ceph's
// volumeprovider. In each pool cluster: core as a cell (cell-apiserver,
// a computelet per host, broker; cellSecrets issues its certificates),
// evpn's agent, ceph's volumeplugin, cloud-hypervisor. The pool releases are
// not awaited: their pods become ready once the hosts' providers answer
// one another (WaitReady).
func InstallCharts(ctx context.Context, e *Env, _ *Nix) error {
	central := e.NodeIPs[ControlPlane(CentralCluster)]
	clients, originators := RandomPassword(), RandomPassword()
	if err := installCentral(ctx, e, central, clients, originators); err != nil {
		return fmt.Errorf("%s: %w", CentralCluster, err)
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
		if err := installPool(ctx, e, c, central, clients, originators, pki); err != nil {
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

func installPool(ctx context.Context, e *Env, c, central, clients, originators string, pki map[string][]byte) error {
	if err := e.EnsureNamespace(ctx, c, SystemNamespace); err != nil {
		return err
	}
	if err := brokerSecret(ctx, e, c); err != nil {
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
			"--set", "cell.server=" + e.CellServer(c), "--set-json", "cell.hosts=" + hosts},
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
// ectobase-cell-broker and one ectobase-hypervisor-<worker> per worker,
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
	secrets := map[string]string{"ectobase-cell-tls": "serving", "ectobase-cell-broker": "broker"}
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

// brokerSecret gives the pool cluster c's broker its way to central: a
// requested token of its brokerAccess ServiceAccount, central's CA and a
// kubeconfig that reads both (as core's kind smoke does).
func brokerSecret(ctx context.Context, e *Env, c string) error {
	token, err := e.Kubectl(ctx, CentralCluster, brokerTokenArgs(c)...)
	if err != nil {
		return err
	}
	caB64, err := e.Kubectl(ctx, CentralCluster, "config", "view", "--raw", "--minify", "-o", "jsonpath={.clusters[0].cluster.certificate-authority-data}")
	if err != nil {
		return err
	}
	ca, err := base64.StdEncoding.DecodeString(strings.TrimSpace(caB64))
	if err != nil {
		return err
	}
	internal, err := Run(ctx, "kind", "get", "kubeconfig", "--internal", "--name", CentralCluster)
	if err != nil {
		return err
	}
	server, err := InternalServer(internal)
	if err != nil {
		return err
	}
	return e.ApplySecret(ctx, c, SystemNamespace, "central-kubeconfig", "Opaque", map[string][]byte{
		"kubeconfig": []byte(BrokerKubeconfig(server)),
		"token":      []byte(strings.TrimSpace(token)),
		"ca.crt":     ca,
	})
}

// brokerTokenArgs are kubectl's arguments (in central) that request the
// token of pool cluster c's broker: valid for credentialLifetime, as the
// migration certificates, so that a kept environment (E2E_KEEP=1, make
// e2e-up) works for 7 days and then needs a new Up.
func brokerTokenArgs(c string) []string {
	return []string{"-n", SystemNamespace, "create", "token", "ectobase-broker-" + Pool(c),
		"--duration=" + credentialLifetime.String()}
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

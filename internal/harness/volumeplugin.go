// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
)

// What provider-ceph's volumeplugin needs so that a volume leaves its host on
// the host's word, without a Fence (its docs/operations.md, "How a holder
// ends"; core docs/deployment.md, "Release statements"): on each host a
// certificate that signs the statement. The volumeprovider checks the signature
// with the cell's CA, which it finds in central.
//
// An older chart runs the plugin as one DaemonSet, signs nothing and ignores
// these values. The downtime benchmark installs both with this harness.

// pluginDaemonSet is the volumeplugin of a chart that knows no hosts.
const pluginDaemonSet = "ceph-volumeplugin"

// pluginSecret holds the certificate of host's volumeplugin, in the release's
// namespace. The chart's name.
func pluginSecret(host string) string { return "ectobase-volumeplugin-" + host }

// releaseSecrets makes the Secret of each volumeplugin of cell c, from c's PKI
// (CellPKI).
func releaseSecrets(ctx context.Context, e *Env, c *Cell, files map[string][]byte) error {
	for _, h := range c.Hosts {
		if err := e.ApplySecret(ctx, SystemNamespace, pluginSecret(h), "Opaque", tlsFiles(files, "volumeplugin-"+h)); err != nil {
			return err
		}
	}
	return nil
}

// tlsFiles are name's certificate and key in files, as a Secret has them.
func tlsFiles(files map[string][]byte, name string) map[string][]byte {
	return map[string][]byte{"tls.crt": files[name+".crt"], "tls.key": files[name+".key"]}
}

// chartHosts are hosts as the charts take them that make a Deployment for each:
// a JSON list with every host on its own node.
func chartHosts(hosts []string) string {
	var list []map[string]string
	for _, h := range hosts {
		list = append(list, map[string]string{"name": h, "node": h})
	}
	b, _ := json.Marshal(list) // of strings: cannot fail
	return string(b)
}

// cephRelease are helm's arguments for provider-ceph's release: the volumeprovider,
// which finds the cells in central, and a volumeplugin on every host; with
// delegation on, it serves the cells directly too.
func cephRelease(e *Env) []string {
	return slices.Concat([]string{"install", "ceph", e.chart("ceph"), "-n", SystemNamespace,
		"-f", e.values("ceph"), "--set", "image.tag=" + e.Tags["ceph"],
		"--set-json", "volumeplugin.hosts=" + chartHosts(AllHosts()),
		"--timeout", "5m"}, e.liveValues("ceph"), e.delegationValues("volumeprovider.enableDelegation"))
}

// installCeph installs provider-ceph's release.
func installCeph(ctx context.Context, e *Env) error {
	if _, err := e.Helm(ctx, cephRelease(e)...); err != nil {
		return err
	}
	perHost, err := e.agentPerHost(ctx, CephAgent)
	if err == nil && !perHost {
		log.Printf("ceph: the volumeplugin is the DaemonSet %s of an older chart: it signs no release", pluginDaemonSet)
	}
	return err
}

// pluginState is what a host's volumeplugin has on record, in its chart's
// default --state-dir.
const pluginState = "/var/lib/ectobase/ceph-volumeplugin/node.json"

// PluginClients are the kernel clients, by address (RBDMapping.ClientAddr), of
// every mapping that host's volumeplugin made since the host started. The kernel
// has one list of mappings for all kind nodes; this says whose each is.
func PluginClients(ctx context.Context, host string) ([]string, error) {
	out, err := Run(ctx, "docker", "exec", host, "cat", pluginState)
	if err != nil {
		return nil, err
	}
	return pluginClients(out)
}

func pluginClients(state string) ([]string, error) {
	var s struct {
		BootID  string `json:"bootID"`
		Records map[string]struct {
			Clients []string `json:"clients"`
		} `json:"records"`
	}
	if err := json.Unmarshal([]byte(state), &s); err != nil {
		return nil, fmt.Errorf("the volumeplugin's state: %w", err)
	}
	if s.BootID == "" {
		return nil, errors.New("the volumeplugin's state names no boot: another format than provider-ceph's node.json")
	}
	var out []string
	for _, r := range s.Records {
		out = append(out, r.Clients...)
	}
	return out, nil
}

// agentPerHost reports whether a is a Deployment per host (Name-<host>), and
// fails unless it is that or a DaemonSet.
func (e *Env) agentPerHost(ctx context.Context, a HostAgent) (bool, error) {
	out, err := e.Kubectl(ctx, "-n", a.Namespace, "get", "deployments,daemonsets", "-l", a.Pods, "-o", "name")
	if err != nil {
		return false, err
	}
	return agentKind(out, a, AllHosts())
}

// agentKind reads agentPerHost's answer from kubectl's list of a's workloads.
func agentKind(list string, a HostAgent, hosts []string) (bool, error) {
	has := map[string]bool{}
	for _, l := range strings.Fields(list) {
		has[l] = true
	}
	if has["daemonset.apps/"+a.Name] && len(has) == 1 {
		return false, nil
	}
	for _, h := range hosts {
		if !has["deployment.apps/"+a.Name+"-"+h] {
			return false, fmt.Errorf("%s is neither a DaemonSet nor a Deployment for each of %v: %s", a.Name, hosts, strings.Join(strings.Fields(list), " "))
		}
	}
	if len(has) != len(hosts) {
		return false, fmt.Errorf("%s has more than a Deployment for each of %v: %s", a.Name, hosts, strings.Join(strings.Fields(list), " "))
	}
	return true, nil
}

// debugfsArgs are docker's arguments that mount debugfs in node, unless it is.
// The volumeplugin reads there which ceph clients the kernel has, and says with
// its statement that none of an attachment is left (provider-ceph
// docs/operations.md, "A client the plugin cannot name"). A host's systemd
// mounts it, kind's node image does not. It must be there before the
// plugin's pod: the pod's /sys is a bind of the node's.
func debugfsArgs(node string) []string {
	return []string{"exec", node, "sh", "-c", "mountpoint -q /sys/kernel/debug || mount -t debugfs debugfs /sys/kernel/debug"}
}

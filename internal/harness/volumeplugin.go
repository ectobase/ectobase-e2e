// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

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

// cephRelease are helm's arguments for provider-ceph's release in central: the
// volumeprovider, which finds the cells there and serves them directly. The
// volumeplugins of the hosts have a release in each cell (hostReleases).
func cephRelease(e *Env) []string {
	return append([]string{"install", "ceph", e.chart("ceph"), "-n", SystemNamespace,
		"-f", e.values("ceph"), "--set", "image.tag=" + e.Tags["ceph"],
		"--timeout", "5m"}, e.liveValues("ceph")...)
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
	out, err := e.Kubectl(ctx, "get", "deployments,daemonsets", "-A", "-l", a.Pods, "-o", "name")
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
// its statement that none of an attachment is left (
// https://ceph.ectobase.dev/install/hosts/#good-to-know). A host's systemd
// mounts it, kind's node image does not. It must be there before the
// plugin's pod: the pod's /sys is a bind of the node's.
func debugfsArgs(node string) []string {
	return []string{"exec", node, "sh", "-c", "mountpoint -q /sys/kernel/debug || mount -t debugfs debugfs /sys/kernel/debug"}
}

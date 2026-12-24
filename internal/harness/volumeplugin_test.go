// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"slices"
	"strings"
	"testing"
)

// Ceph's release gets each cell's CA under its ComputeCell's UID, no two cells
// the same Secret, and a volumeplugin for every host on its own node.
func TestCephRelease(t *testing.T) {
	e := &Env{Repo: "/r", Charts: "/c", Tags: map[string]string{"ceph": "ceph1"}}
	args, err := cephRelease(e, map[string]string{"cell-a": "uid-a", "cell-b": "uid-b"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"install ceph /c/ceph -n ectobase-system -f /r/values/ceph.yaml --set image.tag=ceph1",
		`--set-json volumePools[0].cellCAs=[{"secret":"ceph-a-cell-a-ca","uid":"uid-a"},{"secret":"ceph-a-cell-b-ca","uid":"uid-b"}]`,
		`--set-json volumeplugin.hosts=[{"name":"ectobase-e2e-worker2","node":"ectobase-e2e-worker2"},` +
			`{"name":"ectobase-e2e-worker3","node":"ectobase-e2e-worker3"},{"name":"ectobase-e2e-worker4","node":"ectobase-e2e-worker4"}]`,
	} {
		if got := strings.Join(args, " "); !strings.Contains(got, want) {
			t.Errorf("the release lacks %q: %s", want, got)
		}
	}
	if slices.Contains(args, "/r/values/live-ceph.yaml") {
		t.Errorf("live migration is on without the opt-in: %v", args)
	}
	e.LiveMigration = true
	if args, err = cephRelease(e, map[string]string{"cell-a": "uid-a", "cell-b": "uid-b"}); err != nil || !slices.Contains(args, "/r/values/live-ceph.yaml") {
		t.Errorf("the opt-in is not in the release: %v %v", args, err)
	}
	if _, err := cephRelease(e, map[string]string{"cell-a": "uid-a"}); err == nil {
		t.Error("a release for a cell without a UID: the volumeprovider would take none of its hosts' statements")
	}
}

// An agent is one DaemonSet or a Deployment for each host. Anything else is an
// error: to take half of it off a host would prove nothing.
func TestAgentKind(t *testing.T) {
	a := HostAgent{SystemNamespace, "ceph-volumeplugin", "l=v"}
	hosts := []string{"h1", "h2"}
	for name, c := range map[string]struct {
		list          string
		perHost, fail bool
	}{
		"a DaemonSet":           {"daemonset.apps/ceph-volumeplugin\n", false, false},
		"a Deployment per host": {"deployment.apps/ceph-volumeplugin-h1\ndeployment.apps/ceph-volumeplugin-h2\n", true, false},
		"a host without one":    {"deployment.apps/ceph-volumeplugin-h1\n", false, true},
		"one of no host":        {"deployment.apps/ceph-volumeplugin-h1 deployment.apps/ceph-volumeplugin-h2 deployment.apps/ceph-volumeplugin-h3", false, true},
		"both":                  {"daemonset.apps/ceph-volumeplugin deployment.apps/ceph-volumeplugin-h1 deployment.apps/ceph-volumeplugin-h2", false, true},
		"another DaemonSet":     {"daemonset.apps/other", false, true},
		"none":                  {"", false, true},
	} {
		perHost, err := agentKind(c.list, a, hosts)
		if perHost != c.perHost || (err != nil) != c.fail {
			t.Errorf("%s: per host %v, error %v", name, perHost, err)
		}
	}
}

func TestScaleArgs(t *testing.T) {
	want := []string{"-n", "ectobase-system", "scale", "deployment", "--replicas=0", "ceph-volumeplugin-ectobase-e2e-worker4"}
	if got := scaleArgs(CephAgent, []string{"ectobase-e2e-worker4"}, 0); !slices.Equal(got, want) {
		t.Errorf("scaleArgs = %v, want %v", got, want)
	}
}

// debugfs is mounted in the node alone, and only where it is not yet.
func TestDebugfsArgs(t *testing.T) {
	got := debugfsArgs("ectobase-e2e-worker2")
	if len(got) != 5 || !slices.Equal(got[:4], []string{"exec", "ectobase-e2e-worker2", "sh", "-c"}) ||
		!strings.HasPrefix(got[4], "mountpoint -q /sys/kernel/debug || mount -t debugfs ") {
		t.Errorf("debugfsArgs = %q", got)
	}
}

// The clients are those of every attachment on record. A state in another format is
// an error, not a host without mappings.
func TestPluginClients(t *testing.T) {
	got, err := pluginClients(`{"version":6,"bootID":"b","stagings":{},"records":{
		"att-1":{"volumeID":"v","epoch":1,"clients":["240.1.2.3:0/7","240.1.2.3:0/8"],"ended":true},"att-2":{"volumeID":"w","epoch":2,"clients":["240.9.9.9:0/1"]}}}`)
	slices.Sort(got)
	if want := []string{"240.1.2.3:0/7", "240.1.2.3:0/8", "240.9.9.9:0/1"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("pluginClients = %v, %v; want %v", got, err, want)
	}
	if got, err := pluginClients(`{"version":6,"bootID":"b"}`); err != nil || len(got) != 0 {
		t.Errorf("a plugin that staged nothing: %v, %v", got, err)
	}
	for _, bad := range []string{"", "{}", "[]"} {
		if got, err := pluginClients(bad); err == nil {
			t.Errorf("pluginClients(%q) = %v, want an error", bad, got)
		}
	}
}

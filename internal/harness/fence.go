// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"strings"
)

// The Ceph provider keeps every fenced client's OSD blocklist entry as a
// fence obligation until an operator releases it on evidence
// (provider-ceph docs/operations.md, "Releasing a fence"): an entry
// removed by hand is reinstalled and opens a data-integrity incident. A
// lost host's address (HostLost, CellLost) stays blocklisted until then.

// fenceCLIFlags are the volumeprovider's own Ceph flags, as its chart runs
// it (values/ceph.yaml): its fence commands run with them in its pod.
var fenceCLIFlags = []string{"--ceph-conf=/etc/ceph/ceph.conf", "--ceph-keyring=/etc/ceph/keyring",
	"--ceph-pool=" + CephPool, "--ceph-user=" + CephUser}

// FenceCLI runs `ectobase-ceph-volumeprovider fence <command>` in the
// volumeprovider's pod, with its Ceph flags and args.
func (e *Env) FenceCLI(ctx context.Context, command string, args ...string) (string, error) {
	cmd := append([]string{"-n", ProvidersNamespace, "exec", "deploy/" + CephIdentity, "--",
		"ectobase-ceph-volumeprovider", "fence", command}, fenceCLIFlags...)
	return e.Kubectl(ctx, append(cmd, args...)...)
}

// FenceObligation is one row of `fence list`.
type FenceObligation struct {
	ID, Volume, Holder, Reason, Entry string
}

// ParseFenceList reads `fence list`: the record's seq (its "as of N" line)
// and every obligation.
func ParseFenceList(out string) (seq string, obligations []FenceObligation, err error) {
	cols := map[string]int{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 3 && f[0] == "as" && f[1] == "of":
			seq = f[2]
		case len(f) > 0 && f[0] == "ID":
			for i, c := range f {
				cols[c] = i
			}
		case len(cols) > 0 && len(f) > cols["ENTRY"]+1:
			// The columns up to ENTRY are one field each (later headers have
			// several words); ENTRY is two: its kind and its address.
			obligations = append(obligations, FenceObligation{ID: f[cols["ID"]], Volume: f[cols["VOLUME"]], Holder: f[cols["HOLDER"]],
				Reason: f[cols["REASON"]], Entry: f[cols["ENTRY"]] + " " + f[cols["ENTRY"]+1]})
		}
	}
	if seq == "" || len(cols) == 0 {
		return "", nil, fmt.Errorf("fence list printed no seq or no header:\n%s", out)
	}
	return seq, obligations, nil
}

// HostObligations are the obligations of the lost host at ip for reason:
// its address range's.
func HostObligations(all []FenceObligation, ip, reason string) []FenceObligation {
	var out []FenceObligation
	for _, o := range all {
		if o.Holder == "host/"+ip && o.Reason == reason {
			out = append(out, o)
		}
	}
	return out
}

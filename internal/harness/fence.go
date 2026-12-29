// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// The Ceph provider keeps the address of every fenced credential on the OSD
// blocklist as a fence obligation, until the host's word or an operator's evidence
// ends it, or by itself after 3 to 4 hours, which no run waits for (
// https://ceph.ectobase.dev/how-it-works/fencing/#end-of-a-block): an entry removed by hand is
// reinstalled and opens a data-integrity incident.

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

// LiveHandover is the reason of a Fence, and of what it leaves, if a live migration's
// source did not let go of a volume in time.
const LiveHandover = "LiveHandover"

// CutOff are those of the attachments atts, sources of a live migration, that the
// volumeprovider cut off because they did not let go: by what it owes for them, and by
// its log. The log also has those whose host spoke right afterwards, which ends the
// block early.
func CutOff(atts []string, owed []FenceObligation, log []string) []string {
	var cut []string
	for _, att := range atts {
		if slices.ContainsFunc(owed, func(o FenceObligation) bool { return o.Holder == "attachment/"+att && o.Reason == LiveHandover }) ||
			slices.ContainsFunc(log, func(l string) bool {
				return strings.Contains(l, `"msg":"fenced"`) && strings.Contains(l, `"reason":"`+LiveHandover+`"`) && strings.Contains(l, `"`+att+`"`)
			}) {
			cut = append(cut, att)
		}
	}
	return cut
}

// ParseFenceList reads every obligation of `fence list`.
func ParseFenceList(out string) (obligations []FenceObligation, err error) {
	cols := map[string]int{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		switch {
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
	if len(cols) == 0 {
		return nil, fmt.Errorf("fence list printed no header:\n%s", out)
	}
	return obligations, nil
}

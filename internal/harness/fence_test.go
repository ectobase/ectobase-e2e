// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"reflect"
	"testing"
)

// fence list's output as provider-ceph 7a48a72 prints it.
const fenceListOut = `as of 11
ID           POOL      VOLUME                                HOLDER                                           REASON     UPTO  SINCE                 ENTRY                         LISTED UNTIL          INSTALLED  SHARED WITH  OPEN INCIDENTS
7-80a01770   ectobase  6e629b8d-438d-4be8-91e4-d3fbc4f9dad8  host/172.18.0.2                                  HostLost   3     2026-12-21T19:35:35Z  range 172.18.0.2/32           2106-02-07T06:28:15Z  true       none         none
10-102ce716  ectobase  6e629b8d-438d-4be8-91e4-d3fbc4f9dad8  host/172.18.0.5                                  CellLost   5     2026-12-21T19:44:01Z  range 172.18.0.5/32           2106-02-07T06:28:15Z  true       none         incident-11-4d42e39e
11-0bd30fd0  ectobase  6e629b8d-438d-4be8-91e4-d3fbc4f9dad8  attachment/2987e69a-df66-4add-b678-9c5b85f04e4e  CellLost   5     2026-12-21T19:44:02Z  addr 172.18.0.5:0/305069883   2106-02-07T06:28:15Z  true       none         none
`

func TestParseFenceList(t *testing.T) {
	seq, all, err := ParseFenceList(fenceListOut)
	if err != nil {
		t.Fatal(err)
	}
	if seq != "11" || len(all) != 3 {
		t.Fatalf("seq %q, %d obligations: %+v", seq, len(all), all)
	}
	want := []FenceObligation{{ID: "10-102ce716", Volume: "6e629b8d-438d-4be8-91e4-d3fbc4f9dad8", Holder: "host/172.18.0.5", Reason: "CellLost", Entry: "range 172.18.0.5/32"}}
	if got := HostObligations(all, "172.18.0.5", "CellLost"); !reflect.DeepEqual(got, want) {
		t.Errorf("HostObligations = %+v, want %+v", got, want)
	}
	if got := HostObligations(all, "172.18.0.5", "HostLost"); len(got) != 0 {
		t.Errorf("HostLost obligations of 172.18.0.5: %+v", got)
	}
	if _, _, err := ParseFenceList("no such output"); err == nil {
		t.Error("a list without seq and header parsed")
	}
}

func TestFenceCLIFlags(t *testing.T) {
	want := []string{"--ceph-conf=/etc/ceph/ceph.conf", "--ceph-keyring=/etc/ceph/keyring", "--ceph-pool=ectobase", "--ceph-user=ectobase"}
	if !reflect.DeepEqual(fenceCLIFlags, want) {
		t.Errorf("fenceCLIFlags = %v, want %v", fenceCLIFlags, want)
	}
}

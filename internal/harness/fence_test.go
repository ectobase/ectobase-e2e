// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"reflect"
	"testing"
)

// fence list's output as provider-ceph b50ba6a prints it.
const fenceListOut = `as of 11
ID           POOL      VOLUME                                CELL                                  HOLDER                                           REASON     UPTO  SINCE                 ENTRY                  LISTED UNTIL          INSTALLED  SHARED WITH  OPEN INCIDENTS
7-80a01770   ectobase  6e629b8d-438d-4be8-91e4-d3fbc4f9dad8  unknown                               attachment/0c1f7c31-5b0e-4d1c-9b57-0f3f4c1f4b11  HostLost   3     2026-12-25T19:35:35Z  addr 250.17.3.9:0/0    2106-02-07T06:28:15Z  true       none         none
11-0bd30fd0  ectobase  6e629b8d-438d-4be8-91e4-d3fbc4f9dad8  4ad8a1c5-6f0e-49a4-8a53-54c1f3a3d6a2  attachment/2987e69a-df66-4add-b678-9c5b85f04e4e  CellLost   5     2026-12-25T19:44:02Z  addr 241.200.18.4:0/0  2106-02-07T06:28:15Z  true       none         incident-11-4d42e39e
`

func TestParseFenceList(t *testing.T) {
	got, err := ParseFenceList(fenceListOut)
	if err != nil {
		t.Fatal(err)
	}
	const volume = "6e629b8d-438d-4be8-91e4-d3fbc4f9dad8"
	want := []FenceObligation{
		{ID: "7-80a01770", Volume: volume, Holder: "attachment/0c1f7c31-5b0e-4d1c-9b57-0f3f4c1f4b11", Reason: "HostLost", Entry: "addr 250.17.3.9:0/0"},
		{ID: "11-0bd30fd0", Volume: volume, Holder: "attachment/2987e69a-df66-4add-b678-9c5b85f04e4e", Reason: "CellLost", Entry: "addr 241.200.18.4:0/0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseFenceList = %+v, want %+v", got, want)
	}
	if _, err := ParseFenceList("no such output"); err == nil {
		t.Error("a list without a header parsed")
	}
}

func TestFenceCLIFlags(t *testing.T) {
	want := []string{"--ceph-conf=/etc/ceph/ceph.conf", "--ceph-keyring=/etc/ceph/keyring", "--ceph-pool=ectobase", "--ceph-user=ectobase"}
	if !reflect.DeepEqual(fenceCLIFlags, want) {
		t.Errorf("fenceCLIFlags = %v, want %v", fenceCLIFlags, want)
	}
}

func TestCutOff(t *testing.T) {
	const a = "651894de-c76b-42c3-bb30-5bed775e0bcf"
	fenced := func(att, reason string) string {
		return `{"level":"info","logger":"rbdruntime","msg":"fenced","volume":"v","upToEpoch":11,"holders":["` + att + `"],"reason":"` + reason + `"}`
	}
	owed := func(att, reason string) FenceObligation {
		return FenceObligation{Holder: "attachment/" + att, Reason: reason}
	}
	atts := []string{a + ".11", "b.11", "c.11", "d.11", "e.11"}
	log := []string{
		`{"level":"info","msg":"the host let go","attachment":"b.11"}`,
		fenced("c.11", LiveHandover), // its host spoke right after: nothing is owed
		fenced("d.11", "HostLost"),
		fenced(a+".1", LiveHandover), // an earlier move's
	}
	// WriterHandoff is of a provider that cuts off every source: not one that was late.
	got := CutOff(atts, []FenceObligation{owed("b.11", "WriterHandoff"), owed("e.11", LiveHandover), owed("e.1", LiveHandover)}, log)
	if want := []string{"c.11", "e.11"}; !reflect.DeepEqual(got, want) {
		t.Errorf("CutOff = %v, want %v", got, want)
	}
	if got := CutOff(atts, nil, append(log, fenced(a+".11", LiveHandover))); !reflect.DeepEqual(got, []string{a + ".11", "c.11"}) {
		t.Errorf("CutOff by the log = %v", got)
	}
	if got := CutOff(atts, nil, nil); got != nil {
		t.Errorf("CutOff of a good move = %v", got)
	}
}

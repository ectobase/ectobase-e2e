// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import "testing"

func TestBlocklisted(t *testing.T) {
	var all []OSDMap
	for _, out := range []string{
		`{"epoch":12,"modified":"2026-12-24T01:38:00.000000+0000","blocklist":{"10.0.0.1:0/1":"2106-02-07T06:28:15.000000+0000"},"range_blocklist":{}}`,
		`{"epoch":13,"modified":"2026-12-24T01:38:01.500000+0000","blocklist":{"10.0.0.1:0/1":"2106-02-07T06:28:15.000000+0000","10.0.0.2:0/2":"2106-02-07T06:28:15.420115+0000"},"range_blocklist":{}}`,
		`{"epoch":14,"modified":"2026-12-24T01:38:02.000000+0000","blocklist":{"10.0.0.1:0/1":"2106-02-07T06:28:15.000000+0000","10.0.0.2:0/2":"2106-02-07T06:28:15.420115+0000"},"range_blocklist":{"10.1.0.0:0/24":"x"}}`,
		`{"epoch":15,"modified":"2026-12-24T01:38:04.500000+0000","blocklist":{},"range_blocklist":{"10.1.0.0:0/24":"x"}}`,
	} {
		m, err := parseOSDMap(out)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, m)
	}
	got := Blocklisted(all)
	if len(got) != 2 {
		t.Fatalf("Blocklisted = %+v, want the client of epoch 13 and the range of 14, not what was there before", got)
	}
	if c := got[0]; c.Addr != "10.0.0.2:0/2" || !c.From.Equal(all[1].Modified) || !c.Removed.Equal(all[3].Modified) {
		t.Errorf("the client is %+v", c)
	}
	if c := got[1]; c.Addr != "10.1.0.0:0/24" || !c.Removed.IsZero() {
		t.Errorf("the range is %+v", c)
	}
	for _, bad := range []string{"", "{}", `{"epoch":3,"modified":"","blocklist":{}}`, `{"epoch":3,"modified":"2026-12-24T01:38:00.000000+0000"}`} {
		if m, err := parseOSDMap(bad); err == nil {
			t.Errorf("parseOSDMap(%q) = %+v, want an error", bad, m)
		}
	}
}

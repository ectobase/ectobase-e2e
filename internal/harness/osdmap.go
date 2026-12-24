// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/bench"
)

// OSDMap is one epoch of Ceph's OSD map. The monitors keep the last few
// hundred, so what the blocklist was at any time in a test can be read
// afterwards, without polling it.
type OSDMap struct {
	Epoch int
	// Modified is when the monitor made the map, on its clock (the host's),
	// just before it committed it.
	Modified time.Time
	// Blocklist are its entries, of clients and of ranges, by address.
	Blocklist []bench.BlocklistEntry
}

// ReadOSDMap reads the OSD map of epoch, or the latest if it is 0.
func ReadOSDMap(ctx context.Context, epoch int) (OSDMap, error) {
	args := []string{"osd", "dump", "--format", "json"}
	if epoch != 0 {
		args = []string{"osd", "dump", strconv.Itoa(epoch), "--format", "json"}
	}
	out, err := Ceph(ctx, args...)
	if err != nil {
		return OSDMap{}, err
	}
	return parseOSDMap(out)
}

func parseOSDMap(out string) (OSDMap, error) {
	var d struct {
		Epoch     int               `json:"epoch"`
		Modified  string            `json:"modified"`
		Blocklist map[string]string `json:"blocklist"`
		Ranges    map[string]string `json:"range_blocklist"`
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		return OSDMap{}, fmt.Errorf("osd dump: %w", err)
	}
	at, err := time.Parse("2006-01-02T15:04:05.999999-0700", d.Modified)
	if err != nil || d.Epoch == 0 || d.Blocklist == nil {
		return OSDMap{}, fmt.Errorf("osd dump: epoch %d, modified %q, blocklist %v: %v", d.Epoch, d.Modified, d.Blocklist, err)
	}
	m := OSDMap{Epoch: d.Epoch, Modified: at}
	for _, l := range []map[string]string{d.Blocklist, d.Ranges} {
		for _, addr := range slices.Sorted(maps.Keys(l)) {
			m.Blocklist = append(m.Blocklist, bench.BlocklistEntry{Addr: addr, Until: l[addr]})
		}
	}
	return m, nil
}

// OSDMapsSince are first and every OSD map after it, up to the latest.
func OSDMapsSince(ctx context.Context, first OSDMap) ([]OSDMap, error) {
	last, err := ReadOSDMap(ctx, 0)
	if err != nil {
		return nil, err
	}
	all := []OSDMap{first}
	for e := first.Epoch + 1; e <= last.Epoch; e++ {
		m, err := ReadOSDMap(ctx, e)
		if err != nil {
			return nil, err
		}
		all = append(all, m)
	}
	return all, nil
}

// Blocklisted are the entries that a map of all has and the one before it
// has not, in that order, with when they came and went.
func Blocklisted(all []OSDMap) []bench.BlocklistedClient {
	has := func(m OSDMap, addr string) bool {
		return slices.ContainsFunc(m.Blocklist, func(e bench.BlocklistEntry) bool { return e.Addr == addr })
	}
	var found []bench.BlocklistedClient
	for i := 1; i < len(all); i++ {
		for _, e := range all[i].Blocklist {
			if has(all[i-1], e.Addr) {
				continue
			}
			c := bench.BlocklistedClient{BlocklistEntry: e, From: all[i].Modified}
			for _, later := range all[i+1:] {
				if !has(later, e.Addr) {
					c.Removed = later.Modified
					break
				}
			}
			found = append(found, c)
		}
	}
	return found
}

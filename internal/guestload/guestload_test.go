// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package guestload

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func records(run uint64, n int) []byte {
	b := make([]byte, n*BlockSize)
	for i := range n {
		Fill(b[i*BlockSize:(i+1)*BlockSize], run, uint64(i), int64(1000+i))
	}
	return b
}

func TestCheckStream(t *testing.T) {
	const run, n = 0xabc, 20
	old := records(0xdef, n+1) // an earlier run's, on the same blocks
	good := append(records(run, n), old[n*BlockSize:]...)
	if lost, err := CheckStream(bytes.NewReader(good), run, n); lost != 0 || err != nil {
		t.Fatalf("intact records: %d lost, %v", lost, err)
	}
	for name, c := range map[string]struct {
		damage func(b []byte)
		lost   int
		want   string
	}{
		"a lost write shows the earlier run's record": {func(b []byte) { copy(b[7*BlockSize:8*BlockSize], old[7*BlockSize:]) }, 1, "record 7 of run abc is missing: the block holds record 7 of run def"},
		"a lost write on a fresh disk":                {func(b []byte) { clear(b[7*BlockSize : 8*BlockSize]) }, 1, "record 7 of run abc is missing: the block starts with 0000"},
		"a torn write":                                {func(b []byte) { clear(b[7*BlockSize+512 : 8*BlockSize]) }, 1, "torn or damaged"},
		"one bit":                                     {func(b []byte) { b[7*BlockSize+100] ^= 1 }, 1, "torn or damaged"},
		"a write in another's place":                  {func(b []byte) { copy(b[7*BlockSize:8*BlockSize], b[3*BlockSize:]) }, 1, "holds record 3 of run abc"},
		"a write that nobody acknowledged":            {func(b []byte) { Fill(b[n*BlockSize:], run, n, 1) }, 0, "a record follows the last acknowledged one, 19"},
	} {
		b := bytes.Clone(good)
		c.damage(b)
		if lost, err := CheckStream(bytes.NewReader(b), run, n); lost != c.lost || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %d lost, %v; want %d and %q", name, lost, err, c.lost, c.want)
		}
	}
	if _, err := CheckStream(bytes.NewReader(good[:5*BlockSize]), run, n); err == nil {
		t.Error("a short disk passed")
	}
}

func TestGaps(t *testing.T) {
	var g Gaps
	for _, at := range []int{100, 101, 103, 104, 604, 605, 608, 609, 610, 614, 615} {
		g.Add(time.Duration(at) * time.Millisecond)
	}
	if g.Events != 11 || g.Max() != 500 || g.Longest[0].StartMS != 104 || g.AfterLongest != 7 {
		t.Errorf("Gaps = %+v", g)
	}
	if len(g.Longest) != keptGaps || g.Longest[1].MS != 4 || g.Longest[2].MS != 3 || g.Longest[3].MS != 2 {
		t.Errorf("the longest gaps are %+v", g.Longest)
	}
}

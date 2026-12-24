// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// The guest's write journal: 4 KiB records from journalOffset of the boot
// disk, past the image and the data area, one after another. Record i is
// the line "<i> <uptime> <writer pid> <boot id> <hash of record i-1> <hash>"
// and zeros; the hash is the SHA-256 of the line before it (with its
// newline), so the records form a chain: a missing, changed, repeated or
// foreign record breaks it. The guest writes each with O_DIRECT, once, and
// stops for good at the first error; it lists what the disk acknowledged in
// /tmp/w.acked, in its memory.
const (
	journalOffset = 128 << 20
	journalRecord = 4096
	// journalCleared is the room of 4096 records, several minutes of writing.
	journalCleared = 16
)

// journalWriter is the guest's writer: one shell process, whose counter i
// and hash p live in its memory alone.
var journalWriter = fmt.Sprintf(`b=$(cat /proc/sys/kernel/random/boot_id); i=0; p=0
while [ ! -e /tmp/w.stop ]; do
read u x </proc/uptime
l="$i $u $$ $b $p"
h=$(echo "$l" | sha256sum); h=${h%%%% *}
echo "$l $h" | dd of=/dev/vda bs=%[1]d seek=$((%[2]d+i)) count=1 oflag=direct conv=sync,notrunc 2>/tmp/w.err || { echo $i >/tmp/w.failed; exit 1; }
echo "$l $h" >>/tmp/w.acked
p=$h; i=$((i+1)); sleep 0.05
done
echo $i >/tmp/w.done
`, journalRecord, journalOffset/journalRecord)

// journalTicker counts in the guest's memory, ten times a second, with no
// disk or network involved.
const journalTicker = `n=0
while [ ! -e /tmp/w.stop ]; do read u x </proc/uptime; echo "$n $u" >>/tmp/w.ticks; n=$((n+1)); sleep 0.1; done
`

// journalChunk is how much of a script one console line carries: the
// console takes 900 bytes (cmd/e2e-console).
const journalChunk = 700

// StartJournalScripts are the console lines, in order, that install the
// writer and the ticker in the guest and start them. They first clear
// what an earlier journal left on the disk (journalCleared MiB): a record of it
// after the new one's last would look like one that nobody acknowledged.
func StartJournalScripts() []string {
	lines := []string{fmt.Sprintf("rm -f /tmp/w.* /tmp/t.* && dd if=/dev/zero of=/dev/vda bs=1M seek=%d count=%d oflag=direct conv=notrunc 2>/dev/null", journalOffset>>20, journalCleared)}
	for name, script := range map[string]string{"w": journalWriter, "t": journalTicker} {
		enc := base64.StdEncoding.EncodeToString([]byte(script))
		for len(enc) > 0 {
			n := min(journalChunk, len(enc))
			lines = append(lines, "echo "+enc[:n]+" >>/tmp/"+name+".b64")
			enc = enc[n:]
		}
	}
	return append(lines, "for f in w t; do base64 -d /tmp/$f.b64 >/tmp/$f.sh || exit 1; done; for f in w t; do setsid sh /tmp/$f.sh </dev/null >/dev/null 2>&1 & done")
}

// JournalProgressScript prints how many records the disk acknowledged and
// how many ticks were counted.
const JournalProgressScript = `test ! -e /tmp/w.failed || { echo "failed at $(cat /tmp/w.failed): $(cat /tmp/w.err)"; exit 1; }; echo $(wc -l </tmp/w.acked) $(wc -l </tmp/w.ticks)`

// StopJournalScript stops both and prints the writer's count, the SHA-256 of
// its list, and of the ticks: their number, how many were out of
// sequence, and the longest pause between two in the guest's own time.
const StopJournalScript = `touch /tmp/w.stop; for i in $(seq 50); do test -e /tmp/w.done -o -e /tmp/w.failed && break; sleep 0.1; done; ` +
	`test ! -e /tmp/w.failed || { echo "failed at $(cat /tmp/w.failed): $(cat /tmp/w.err)"; exit 1; }; ` +
	`h=$(sha256sum /tmp/w.acked); echo $(cat /tmp/w.done) ${h%% *} $(awk '$1!=NR-1{b++} NR>1&&$2-p>g{g=$2-p} {p=$2} END{print NR, b+0, g+0}' /tmp/w.ticks)`

// JournalEnd is what StopJournalScript printed.
type JournalEnd struct {
	// Records the disk acknowledged, and the SHA-256 of the guest's list.
	Records int
	Hash    string
	// Ticks counted, of them Broken out of sequence, and the longest pause
	// between two, in seconds of the guest's uptime.
	Ticks, Broken int
	LongestPause  float64
}

// ParseJournalEnd reads StopJournalScript's output.
func ParseJournalEnd(out string) (JournalEnd, error) {
	var e JournalEnd
	if n, err := fmt.Sscan(out, &e.Records, &e.Hash, &e.Ticks, &e.Broken, &e.LongestPause); err != nil {
		return JournalEnd{}, fmt.Errorf("%d fields of the journal's end in %q: %w", n, out, err)
	}
	return e, nil
}

// JournalEntry is one record as it is on the disk.
type JournalEntry struct {
	Seq    int
	Uptime float64
	PID    int
	BootID string
}

// ReadJournal reads the first n records, and the one after them, of volume
// uid's image from Ceph itself, past every host's mapping.
func ReadJournal(ctx context.Context, uid string, n int) (string, error) {
	return Run(ctx, "docker", "exec", CephContainer, "sh", "-c",
		fmt.Sprintf(`rbd -c /out/ceph.conf -k /out/ceph.client.admin.keyring --no-progress export "$0" - | tail -c +%d | head -c %d`, journalOffset+1, (n+1)*journalRecord),
		CephPool+"/"+uid+"/disk")
}

// CheckJournal verifies that raw (ReadJournal) is the chain of exactly
// end.Records records, that nothing follows it, and that it is the list the
// guest holds in its memory: every write the disk acknowledged is there,
// once, unchanged and in order.
func CheckJournal(raw string, end JournalEnd) ([]JournalEntry, error) {
	if want := (end.Records + 1) * journalRecord; len(raw) != want {
		return nil, fmt.Errorf("read %d bytes of the journal, want %d", len(raw), want)
	}
	all := sha256.New()
	prev := "0"
	entries := make([]JournalEntry, 0, end.Records)
	for i := range end.Records + 1 {
		rec := raw[i*journalRecord : (i+1)*journalRecord]
		text := strings.TrimRight(rec, "\x00")
		if i == end.Records {
			if text != "" {
				return nil, fmt.Errorf("a record follows the last acknowledged one, %d: %.200q", i-1, text)
			}
			break
		}
		f := strings.Fields(text)
		if len(f) != 6 || !strings.HasSuffix(text, "\n") {
			return nil, fmt.Errorf("record %d is not one: %.200q", i, text)
		}
		e := JournalEntry{BootID: f[3]}
		var errs [3]error
		e.Seq, errs[0] = strconv.Atoi(f[0])
		e.Uptime, errs[1] = strconv.ParseFloat(f[1], 64)
		e.PID, errs[2] = strconv.Atoi(f[2])
		if errs != [3]error{} || e.Seq != i {
			return nil, fmt.Errorf("record %d says %q", i, text)
		}
		if f[4] != prev {
			return nil, fmt.Errorf("record %d follows the hash %s, want record %d's, %s", i, f[4], i-1, prev)
		}
		sum := sha256.Sum256([]byte(strings.Join(f[:5], " ") + "\n"))
		if prev = hex.EncodeToString(sum[:]); f[5] != prev {
			return nil, fmt.Errorf("record %d hashes to %s, but says %s", i, prev, f[5])
		}
		_, _ = all.Write([]byte(text))
		entries = append(entries, e)
	}
	if got := hex.EncodeToString(all.Sum(nil)); got != end.Hash {
		return nil, fmt.Errorf("the disk's %d records hash to %s, the guest's list of them to %s", end.Records, got, end.Hash)
	}
	return entries, nil
}

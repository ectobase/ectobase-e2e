// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package guestload is what the live migration benchmark's guest program
// (cmd/e2e-guest) and the suite share: the records the guest writes and the
// reports it prints. It uses the standard library only: nix/guest.nix builds
// it into the guest without the module's dependencies.
package guestload

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

const (
	// BlockSize is a record's size: one O_DIRECT write.
	BlockSize = 4096
	// Offset is where the records start on every disk: past the guest's
	// image and the suite's data area.
	Offset = 128 << 20

	magic      = 0x65637462656e6368 // "ectbench"
	headerSize = 32
	crcAt      = BlockSize - 4
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Fill makes b, of BlockSize bytes, record seq of run: magic, run, seq and
// the time it was issued (ns, the guest's), then bytes that run and seq
// determine, then a CRC-32C of all of it.
func Fill(b []byte, run, seq uint64, at int64) {
	le := binary.LittleEndian
	le.PutUint64(b[0:], magic)
	le.PutUint64(b[8:], run)
	le.PutUint64(b[16:], seq)
	le.PutUint64(b[24:], uint64(at))
	x := run ^ seq*0x9e3779b97f4a7c15
	for i := headerSize; i+8 <= crcAt; i += 8 {
		x += 0x9e3779b97f4a7c15
		z := (x ^ x>>30) * 0xbf58476d1ce4e5b9
		z = (z ^ z>>27) * 0x94d049bb133111eb
		le.PutUint64(b[i:], z^z>>31)
	}
	le.PutUint32(b[crcAt-4:], 0)
	le.PutUint32(b[crcAt:], crc32.Checksum(b[:crcAt], castagnoli))
}

// Check is nil when b is record seq of run, unchanged. want is scratch
// space of BlockSize bytes.
func Check(b, want []byte, run, seq uint64) error {
	le := binary.LittleEndian
	Fill(want, run, seq, int64(le.Uint64(b[24:])))
	if string(b) == string(want) {
		return nil
	}
	switch {
	case le.Uint64(b[0:]) != magic:
		return fmt.Errorf("record %d of run %x is missing: the block starts with %x", seq, run, b[:headerSize])
	case le.Uint32(b[crcAt:]) != crc32.Checksum(b[:crcAt], castagnoli):
		return fmt.Errorf("record %d of run %x is torn or damaged: its checksum is wrong", seq, run)
	default:
		return fmt.Errorf("record %d of run %x is missing: the block holds record %d of run %x", seq, run, le.Uint64(b[16:]), le.Uint64(b[8:]))
	}
}

// maxProblems is how many bad records CheckStream describes.
const maxProblems = 5

// CheckStream reads the records 0 to n-1 of run from r, every one of which
// the disk acknowledged, and the block after them, which must not be of this
// run. It returns how many are lost (missing or damaged) and an error that
// describes the first few.
func CheckStream(r io.Reader, run uint64, n int) (lost int, err error) {
	in := bufio.NewReaderSize(r, 1<<20)
	b, want := make([]byte, BlockSize), make([]byte, BlockSize)
	var errs []error
	for seq := range uint64(n) {
		if _, err := io.ReadFull(in, b); err != nil {
			return lost, errors.Join(append(errs, fmt.Errorf("reading record %d of %d: %w", seq, n, err))...)
		}
		if err := Check(b, want, run, seq); err != nil {
			if lost++; len(errs) < maxProblems {
				errs = append(errs, err)
			}
		}
	}
	switch _, err := io.ReadFull(in, b); {
	case err != nil:
		errs = append(errs, fmt.Errorf("reading the block after the last record: %w", err))
	case Check(b, want, run, uint64(n)) == nil:
		errs = append(errs, fmt.Errorf("a record follows the last acknowledged one, %d", n-1))
	}
	return lost, errors.Join(errs...)
}

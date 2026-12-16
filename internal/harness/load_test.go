// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestPlainArchive(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "image.tar")
	if err := os.WriteFile(plain, []byte("a tar"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := plainArchive(plain, dir); err != nil || got != plain {
		t.Errorf("plainArchive of an uncompressed file = %q, %v; want the file itself", got, err)
	}
	gz := filepath.Join(dir, "image.tar.gz")
	f, err := os.Create(gz)
	if err != nil {
		t.Fatal(err)
	}
	w := gzip.NewWriter(f)
	if _, err := w.Write([]byte("a tar")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := plainArchive(gz, dir)
	if err != nil || got == gz || filepath.Dir(got) != dir {
		t.Fatalf("plainArchive of a gzip file = %q, %v; want a new file in %s", got, err, dir)
	}
	if b, err := os.ReadFile(got); err != nil || string(b) != "a tar" {
		t.Errorf("decompressed %q, %v; want %q", b, err, "a tar")
	}
}

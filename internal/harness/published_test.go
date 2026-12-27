// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// TestFindPublished: only what the registry has is pulled. Nothing else is an error, and the registry
// is not asked for an image that is built anyway.
func TestFindPublished(t *testing.T) {
	built := filepath.Join(t.TempDir(), "image.tar.gz")
	if err := os.WriteFile(built, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	images := map[string]NixImage{
		"published": {Ref: PublishedImages + "a:1234567", Path: "/nothing"},
		"missing":   {Ref: PublishedImages + "b:1234567", Path: "/nothing"},
		"changed":   {Ref: PublishedImages + "c:1234567-dirty", Path: "/nothing"},
		"built":     {Ref: PublishedImages + "d:1234567", Path: built},
		"own":       {Ref: HostkitRef("1234567"), Path: "/nothing"},
	}
	look := func(_ context.Context, ref string) error {
		switch ref {
		case PublishedImages + "a:1234567":
			return nil
		case PublishedImages + "b:1234567":
			return errors.New("manifest unknown")
		}
		t.Errorf("the registry was asked for %s", ref)
		return nil
	}
	want := map[string]string{"published": PublishedImages + "a:1234567"}
	if got := findPublished(t.Context(), images, look); !maps.Equal(got, want) {
		t.Errorf("pulled %v, want %v", got, want)
	}

	t.Setenv(BuildImagesEnv, "1")
	never := func(_ context.Context, ref string) error {
		t.Errorf("with %s=1 the registry was asked for %s", BuildImagesEnv, ref)
		return nil
	}
	if got := findPublished(t.Context(), images, never); len(got) != 0 {
		t.Errorf("with %s=1 it pulls %v", BuildImagesEnv, got)
	}
}

// TestImageArchive: an image that cannot be pulled after all is built.
func TestImageArchive(t *testing.T) {
	bin, repo, dir := t.TempDir(), t.TempDir(), t.TempDir()
	stored := filepath.Join(bin, "stored.tar")
	for path, content := range map[string]string{
		stored: "from Nix",
		// It writes the archive, the last argument docker-archive:PATH:NAME:TAG, unless the name has "gone".
		filepath.Join(bin, "skopeo"): "#!/bin/sh\nfor last; do :; done\nf=${last#docker-archive:}; printf pulled >\"${f%%:*}\"\ncase $last in *gone*) echo 'manifest unknown' >&2; exit 1 ;; esac\n",
		filepath.Join(bin, "nix"):    "#!/bin/sh\necho " + stored + "\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for _, c := range []struct {
		ref, content string
		temporary    bool
	}{
		{PublishedImages + "a:1234567", "pulled", true},
		{PublishedImages + "gone:1234567", "from Nix", false},
		{"", "from Nix", false},
	} {
		archive, temporary, err := imageArchive(t.Context(), &Nix{Repo: repo}, "image-a", c.ref, dir)
		if err != nil {
			t.Fatalf("%q: %v", c.ref, err)
		}
		if b, err := os.ReadFile(archive); err != nil || string(b) != c.content || temporary != c.temporary {
			t.Errorf("%q: %s has %q (%v), temporary %t; want %q, %t", c.ref, archive, b, err, temporary, c.content, c.temporary)
		}
		if temporary {
			_ = os.Remove(archive)
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("%q: %v is left", c.ref, left)
		}
	}
}

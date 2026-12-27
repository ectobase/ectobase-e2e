// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"bufio"
	"compress/gzip"
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// LoadImages decompresses the archives into a directory imagesTempPrefix*
// under imagesTempParent: the literal /tmp (a tmpfs here), not $TMPDIR,
// because nix develop sets TMPDIR per shell (/tmp/nix-shell.XXXXXX) and
// never removes it, so a Down in another shell could not find what a
// hard-killed LoadImages left. Down removes such directories
// (removeImageTemps).
const (
	imagesTempParent = "/tmp"
	imagesTempPrefix = "ectobase-e2e-images-"
)

// LoadImages loads every component image into the nodes that run it with
// kind load image-archive, from its Nix-built archive (decompressed into
// a temporary file when gzipped). The images never enter Docker: nothing
// to remove afterwards, no second copy in /var/lib/docker.
func LoadImages(ctx context.Context, e *Env, n *Nix) error {
	return loadImages(ctx, n, e.images())
}

// loadImages loads images into the nodes that run them (LoadImages).
func loadImages(ctx context.Context, n *Nix, images []Image) error {
	tmp, err := os.MkdirTemp(imagesTempParent, imagesTempPrefix)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for _, img := range images {
		p, err := n.Path(ctx, img.Attr)
		if err != nil {
			return err
		}
		archive, err := plainArchive(p, tmp)
		if err != nil {
			return err
		}
		if _, err := Run(ctx, "kind", "load", "image-archive", archive, "--name", Cluster, "--nodes", strings.Join(img.Targets(), ",")); err != nil {
			return err
		}
		if archive != p {
			if err := os.Remove(archive); err != nil {
				return err
			}
		}
		log.Printf("images: %s loaded", img.Attr)
	}
	return nil
}

// plainArchive returns path when it is not gzipped, or an uncompressed
// copy of it in dir.
func plainArchive(path, dir string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	br := bufio.NewReader(f)
	magic, err := br.Peek(2)
	if err != nil || magic[0] != 0x1f || magic[1] != 0x8b {
		return path, nil
	}
	zr, err := gzip.NewReader(br)
	if err != nil {
		return "", err
	}
	out, err := os.CreateTemp(dir, "image-*.tar")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, zr); err != nil {
		_ = out.Close()
		return "", err
	}
	return out.Name(), out.Close()
}

// InstallConsole copies e2e-console onto every host (ConsolePath).
func InstallConsole(ctx context.Context, e *Env, _ *Nix) error {
	for _, node := range AllHosts() {
		if _, err := Run(ctx, "docker", "exec", node, "mkdir", "-p", filepath.Dir(ConsolePath)); err != nil {
			return err
		}
		if _, err := Run(ctx, "docker", "cp", e.ConsoleBin(), node+":"+ConsolePath); err != nil {
			return err
		}
	}
	return nil
}

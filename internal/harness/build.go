// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// BuildAll builds, with Nix, the charts, the guest, the suite's own images
// and the component images that are not published (findPublished; LoadImages
// pulls the others), and with Go the static e2e-console; it records the
// image tags (each input's revision) and the store paths.
func BuildAll(ctx context.Context, e *Env, n *Nix) error {
	images := slices.Clone(e.images())
	var attrs []string
	for _, img := range images {
		attrs = append(attrs, img.Attr)
	}
	found, err := n.Images(ctx, attrs...)
	if err != nil {
		return err
	}
	for _, img := range images {
		ref := found[img.Attr].Ref
		e.Tags[img.Repo] = ref[strings.LastIndex(ref, ":")+1:]
	}
	e.Published = findPublished(ctx, found, lookFor)
	log.Printf("build: tags %v; %d of %d images are pulled", e.Tags, len(e.Published), len(images))
	images = slices.DeleteFunc(images, func(img Image) bool { return e.Published[img.Attr] != "" })
	if err := n.Build(ctx, buildAttrs(images)...); err != nil {
		return err
	}
	if e.Charts, err = n.Path(ctx, "charts"); err != nil {
		return err
	}
	if e.Guest, err = n.Path(ctx, "guest"); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(e.ConsoleBin()), 0o755); err != nil {
		return err
	}
	if _, err := (Cmd{Name: "go", Args: []string{"build", "-trimpath", "-ldflags=-s -w", "-o", e.ConsoleBin(), "./cmd/e2e-console"}, Dir: e.Repo, Env: []string{"CGO_ENABLED=0"}}).Run(ctx); err != nil {
		return err
	}
	return e.Save()
}

// buildAttrs are the flake outputs BuildAll builds, images among them.
func buildAttrs(images []Image) []string {
	attrs := []string{"charts", "guest", "image-e2e-registry", NetworkManifest, CertManagerManifest} // and the hostkit, among images
	for _, img := range slices.Concat(NetworkImages, CertManagerImages, images) {
		attrs = append(attrs, img.Attr)
	}
	return attrs
}

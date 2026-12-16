// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"log"
	"os"
	"path/filepath"
)

// BuildAll builds, with Nix, every component image, the charts, the guest
// and the suite's own images, and with Go the static e2e-console; it
// records the image tags (each input's revision) and the store paths.
func BuildAll(ctx context.Context, e *Env, n *Nix) error {
	attrs := []string{"charts", "guest", "image-e2e-hostkit", "image-e2e-registry"}
	for _, img := range Images {
		attrs = append(attrs, img.Attr)
	}
	if err := n.Build(ctx, attrs...); err != nil {
		return err
	}
	for _, img := range Images {
		if e.Tags[img.Repo] != "" {
			continue
		}
		tag, err := n.Eval(ctx, img.Attr+".imageTag")
		if err != nil {
			return err
		}
		e.Tags[img.Repo] = tag
	}
	tag, err := n.Eval(ctx, "image-e2e-hostkit.imageTag")
	if err != nil {
		return err
	}
	e.Tags["e2e"] = tag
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
	log.Printf("build: tags %v", e.Tags)
	return e.Save()
}

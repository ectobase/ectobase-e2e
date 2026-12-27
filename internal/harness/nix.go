// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Nix builds and evaluates the flake's outputs. Every call carries
// E2E_NIX_FLAGS (make LOCAL=1: --override-input <input> git+file://…);
// with E2E_VERBOSE=1 their standard error (the build log) shows as it
// comes.
type Nix struct {
	Repo  string
	Flags []string
}

// NewNix is the flake of repo. E2E_NIX_FLAGS is split on white space, so
// no flag may hold a space: a checkout under a path with spaces cannot be
// passed with LOCAL=1 (make's $(abspath) splits such a path, too).
func NewNix(repo string) *Nix {
	return &Nix{Repo: repo, Flags: strings.Fields(os.Getenv("E2E_NIX_FLAGS"))}
}

func (n *Nix) nix(ctx context.Context, verb string, args ...string) (string, error) {
	all := append(append([]string{verb}, n.Flags...), args...)
	return Cmd{Name: "nix", Args: all, Dir: n.Repo, ShowStderr: true}.Run(ctx)
}

// Build builds the outputs attrs (in one call, so Nix builds them in
// parallel).
func (n *Nix) Build(ctx context.Context, attrs ...string) error {
	args := []string{"--no-link"}
	for _, a := range attrs {
		args = append(args, ".#"+a)
	}
	_, err := n.nix(ctx, "build", args...)
	return err
}

// Path builds attr (a single output) and returns its store path. A link in the state
// directory keeps it from the garbage collector of Nix while the environment is up.
func (n *Nix) Path(ctx context.Context, attr string) (string, error) {
	links := filepath.Join(StateDir(n.Repo), "nix")
	if err := os.MkdirAll(links, 0o755); err != nil {
		return "", err
	}
	out, err := n.nix(ctx, "build", "--out-link", filepath.Join(links, attr), "--print-out-paths", ".#"+attr)
	return strings.TrimSpace(out), err
}

// Eval returns attr's string value: standard output only, because with
// --override-input nix prints "• Updated input …" on standard error.
func (n *Nix) Eval(ctx context.Context, attr string) (string, error) {
	out, err := n.nix(ctx, "eval", "--raw", ".#"+attr)
	return strings.TrimSpace(out), err
}

// NixImage is an image output that need not be built.
type NixImage struct {
	// Ref is the image's reference, name:tag.
	Ref string `json:"ref"`
	// Path is the store path of its archive, which exists once it was built.
	Path string `json:"path"`
}

// Images evaluates the image outputs attrs, without a build.
func (n *Nix) Images(ctx context.Context, attrs ...string) (map[string]NixImage, error) {
	out, err := n.nix(ctx, "eval", "--json", ".#packages.x86_64-linux", "--apply",
		`p: builtins.mapAttrs (_: i: { ref = "${i.imageName}:${i.imageTag}"; path = i.outPath; }) { inherit (p) `+strings.Join(attrs, " ")+`; }`)
	if err != nil {
		return nil, err
	}
	images := map[string]NixImage{}
	return images, json.Unmarshal([]byte(out), &images)
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"os"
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

// Path builds attr (a single output) and returns its store path.
func (n *Nix) Path(ctx context.Context, attr string) (string, error) {
	out, err := n.nix(ctx, "build", "--no-link", "--print-out-paths", ".#"+attr)
	return strings.TrimSpace(out), err
}

// Eval returns attr's string value: standard output only, because with
// --override-input nix prints "• Updated input …" on standard error.
func (n *Nix) Eval(ctx context.Context, attr string) (string, error) {
	out, err := n.nix(ctx, "eval", "--raw", ".#"+attr)
	return strings.TrimSpace(out), err
}

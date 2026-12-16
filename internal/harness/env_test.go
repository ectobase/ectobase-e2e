// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewEnvSaveLoad(t *testing.T) {
	repo := t.TempDir()
	e, err := NewEnv(repo)
	if err != nil {
		t.Fatal(err)
	}
	e.Tags["ectobase"] = "fe27804"
	e.NodeIPs["ectobase-pool-a-worker"] = "172.18.0.3"
	e.RegistryPassword = "secret"
	if err := e.AddLoadedImage("localhost/x:1"); err != nil {
		t.Fatal(err)
	}
	got, ok, err := LoadEnv(repo)
	if err != nil || !ok {
		t.Fatalf("LoadEnv = %v, %v; want ok", ok, err)
	}
	if got.Dir != StateDir(repo) || got.Repo != repo {
		t.Errorf("Dir, Repo = %q, %q; want %q, %q", got.Dir, got.Repo, StateDir(repo), repo)
	}
	if got.Tags["ectobase"] != "fe27804" || got.NodeIPs["ectobase-pool-a-worker"] != "172.18.0.3" ||
		got.RegistryPassword != "secret" || len(got.LoadedImages) != 1 {
		t.Errorf("loaded %+v, want what was saved", got)
	}
	info, err := os.Stat(got.Path("env.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("env.json has mode %v; want 0600", info.Mode().Perm())
	}
	if _, err := NewEnv(repo); err == nil {
		t.Error("a second NewEnv over an existing state directory succeeded")
	}
}

func TestLoadEnvWithoutState(t *testing.T) {
	repo := t.TempDir()
	e, ok, err := LoadEnv(repo)
	if err != nil || ok {
		t.Fatalf("LoadEnv = %v, %v; want not ok, no error", ok, err)
	}
	if e.Tags == nil || e.NodeIPs == nil || e.Dir != StateDir(repo) {
		t.Errorf("empty Env %+v: want its maps and Dir set", e)
	}
	if _, err := os.Stat(StateDir(repo)); err == nil {
		t.Error("LoadEnv made the state directory")
	}
}

func TestSaveMakesTheStateDirectory(t *testing.T) {
	repo := t.TempDir()
	e, _, err := LoadEnv(repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.AddLoadedImage("localhost/x:1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := LoadEnv(repo); err != nil || !ok {
		t.Fatalf("after Save: LoadEnv = %v, %v; want ok", ok, err)
	}
}

func TestRepoRoot(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"go.mod", "flake.nix"} {
		if err := os.WriteFile(filepath.Join(root, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := RepoRoot(sub); err != nil || got != root {
		t.Errorf("RepoRoot(%s) = %q, %v; want %q", sub, got, err, root)
	}
	if _, err := RepoRoot(t.TempDir()); err == nil {
		t.Error("RepoRoot outside a repository succeeded")
	}
}

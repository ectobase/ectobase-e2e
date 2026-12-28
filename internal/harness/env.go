// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
)

// Env is what Up made, kept in the state directory's env.json, so that
// Down, the suite and e2e-env find it again.
type Env struct {
	// Dir is the state directory, <repository>/.e2e.
	Dir string `json:"-"`
	// Repo is the repository's root.
	Repo string `json:"-"`
	// Tags are the image tags per repository: ectobase, ceph, ch, evpn,
	// local-ephemeral and ovn (each input's revision), and e2e (this repository's).
	Tags map[string]string `json:"tags,omitempty"`
	// Published are the references of the images that LoadImages pulls, by flake output; the
	// others come from Nix.
	Published map[string]string `json:"published,omitempty"`
	// Charts holds the charts (flake output charts): ectobase, ceph,
	// ch, evpn, local-ephemeral and ovn.
	Charts string `json:"charts,omitempty"`
	// Guest holds the guest's disk.raw (flake output guest).
	Guest string `json:"guest,omitempty"`
	// Subnet is the kind network's IPv4 subnet.
	Subnet string `json:"subnet,omitempty"`
	// NodeIPs are the kind nodes' IPv4 addresses, by node name.
	NodeIPs map[string]string `json:"nodeIPs,omitempty"`
	// CentralIP is central's external endpoint's address (CentralContainer).
	CentralIP string `json:"centralIP,omitempty"`
	// CephIP is the Ceph container's address, its monitor's.
	CephIP string `json:"cephIP,omitempty"`
	// RegistryHostPort is the registry on the host: 127.0.0.1:<port>.
	RegistryHostPort string `json:"registryHostPort,omitempty"`
	// RegistryPassword is the registry user's password.
	RegistryPassword string `json:"registryPassword,omitempty"`
	// LiveMigration: Up turned the experimental live migration on
	// (LiveMigrationEnv).
	LiveMigration bool `json:"liveMigration,omitempty"`
	// LocalEphemeral: Up installed the local ephemeral disks (LocalEphemeralEnv).
	LocalEphemeral bool `json:"localEphemeral,omitempty"`
	// OVN: Up installed OVN beside evpn (OVNEnv).
	OVN bool `json:"ovn,omitempty"`
	// LoadedImages are the Docker images this run loaded; Down removes them.
	LoadedImages []string `json:"loadedImages,omitempty"`
}

const envFile = "env.json"

// StateDir is repo's state directory.
func StateDir(repo string) string { return filepath.Join(repo, ".e2e") }

// NewEnv makes repo's state directory, which must not exist yet, and saves
// an empty Env in it.
func NewEnv(repo string) (*Env, error) {
	dir := StateDir(repo)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, fmt.Errorf("making the state directory: %w", err)
	}
	e := &Env{Dir: dir, Repo: repo}
	e.init()
	return e, e.Save()
}

// LoadEnv reads repo's Env. Without one it returns an empty Env (Dir and
// Repo set, nothing written) and false.
func LoadEnv(repo string) (*Env, bool, error) {
	e := &Env{Dir: StateDir(repo), Repo: repo}
	b, err := os.ReadFile(e.Path(envFile))
	if errors.Is(err, fs.ErrNotExist) {
		e.init()
		return e, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal(b, e); err != nil {
		return nil, false, fmt.Errorf("reading %s: %w", e.Path(envFile), err)
	}
	e.init()
	return e, true, nil
}

func (e *Env) init() {
	if e.Tags == nil {
		e.Tags = map[string]string{}
	}
	if e.NodeIPs == nil {
		e.NodeIPs = map[string]string{}
	}
}

// Save writes env.json (0600: it holds the registry's password), making
// the state directory when it is missing (Down may load an image without
// one).
func (e *Env) Save() error {
	if err := os.MkdirAll(e.Dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	tmp := e.Path(envFile + ".tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, e.Path(envFile))
}

// Path is a path in the state directory.
func (e *Env) Path(elem ...string) string {
	return filepath.Join(append([]string{e.Dir}, elem...)...)
}

// Kubeconfig is the cluster's kubeconfig, written by kind.
func (e *Env) Kubeconfig() string { return e.Path(Cluster + ".kubeconfig") }

// CellAdminKubeconfig is the kubeconfig of cell c with the cell-admin
// certificate (cellCredentials writes it).
func (e *Env) CellAdminKubeconfig(c *Cell) string { return e.Path(c.Name + "-admin.kubeconfig") }

// HypervisorKubeconfig is the kubeconfig of host's cell with host's own
// certificate, as its computelet has it (cellCredentials writes it).
func (e *Env) HypervisorKubeconfig(host string) string {
	return e.Path("hypervisor-" + host + ".kubeconfig")
}

// CellServer is the URL of cell c's cell-apiserver: its NodePort on the
// infra node's IP (the chart's cell.service), where the cell-apiserver
// runs. The computelets are hostNetwork, so HostLoss's rules on that IP
// and port cut exactly the cell endpoint (cell-apiserver spec §8.3,
// HostLoss).
func (e *Env) CellServer(c *Cell) string {
	return "https://" + net.JoinHostPort(e.NodeIPs[InfraNode], strconv.Itoa(c.NodePort))
}

// ConsoleBin is e2e-console as Build compiles it.
func (e *Env) ConsoleBin() string { return e.Path("bin", "e2e-console") }

// AddLoadedImage records a Docker image this run loaded.
func (e *Env) AddLoadedImage(ref string) error {
	e.LoadedImages = append(e.LoadedImages, ref)
	return e.Save()
}

// RepoRoot is the repository's root at or above dir: the first directory
// with both go.mod and flake.nix.
func RepoRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for d := abs; ; d = filepath.Dir(d) {
		if exists(filepath.Join(d, "go.mod")) && exists(filepath.Join(d, "flake.nix")) {
			return d, nil
		}
		if d == filepath.Dir(d) {
			return "", fmt.Errorf("no repository root (go.mod and flake.nix) at or above %s", abs)
		}
	}
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

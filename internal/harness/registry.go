// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	// RegistryUser is the registry's only user.
	RegistryUser = "e2e"
	// GuestRepo and GuestTag name the guest disk artifact.
	GuestRepo = "e2e/guest"
	GuestTag  = "v1"
	// The ectobase disk artifact (https://ectobase.dev/providers/disk-artifact/).
	DiskArtifactType      = "application/vnd.ectobase.disk.v1"
	DiskRawMediaType      = "application/vnd.ectobase.disk.v1.raw"
	VirtualSizeAnnotation = "dev.ectobase.disk.virtual-size"
)

// RegistryRef is the registry image (flake output image-e2e-registry).
func RegistryRef(tag string) string { return "localhost/ectobase-e2e/registry:" + tag }

// GuestReference is the guest disk artifact as the cluster pulls it.
func GuestReference() string { return RegistryAlias + ":5000/" + GuestRepo + ":" + GuestTag }

// registryConfig is distribution's configuration: filesystem storage in
// the container (it goes with it), and secret as http.secret (without one,
// distribution generates one at start and warns about it). Unless it is open to
// everybody, it asks for a login (basic auth from htpasswd).
func registryConfig(secret string, open bool) string {
	c := `version: 0.1
log:
  level: info
storage:
  filesystem:
    rootdirectory: /var/lib/registry
  delete:
    enabled: true
http:
  addr: 0.0.0.0:5000
  secret: ` + secret + "\n"
	if open {
		return c
	}
	return c + `auth:
  htpasswd:
    realm: ectobase-e2e
    path: /etc/registry/htpasswd
`
}

// Htpasswd is an htpasswd line for user with a bcrypt hash of password.
func Htpasswd(user, password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return user + ":" + string(h) + "\n", nil
}

// DockerConfigJSON is the .dockerconfigjson of a
// kubernetes.io/dockerconfigjson Secret for user at server.
func DockerConfigJSON(server, user, password string) ([]byte, error) {
	auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
	return json.Marshal(map[string]any{
		"auths": map[string]any{
			server: map[string]string{"username": user, "password": password, "auth": auth},
		},
	})
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// StartRegistry runs the registry on the kind network as registry.e2e
// (basic auth, a random password), published on 127.0.0.1 for the host,
// and pushes the guest disk to it as an ectobase disk artifact (raw). With the local
// ephemeral disks it asks for no login (LocalEphemeralEnv).
func StartRegistry(ctx context.Context, e *Env, n *Nix) error {
	ref := RegistryRef(e.Tags["e2e"])
	if err := ensureDockerImage(ctx, e, ref, true, func() error {
		p, err := n.Path(ctx, "image-e2e-registry")
		if err != nil {
			return err
		}
		_, err = Run(ctx, "docker", "load", "-i", p)
		return err
	}); err != nil {
		return err
	}
	e.RegistryPassword = randomHex(16)
	if err := e.Save(); err != nil {
		return err
	}
	dir := e.Path("registry")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	hp, err := Htpasswd(RegistryUser, e.RegistryPassword)
	if err != nil {
		return err
	}
	// Mounted read-only into the container, whose root reads them; the
	// htpasswd holds a bcrypt hash, not the password.
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(registryConfig(randomHex(16), e.LocalEphemeral)), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "htpasswd"), []byte(hp), 0o644); err != nil {
		return err
	}
	if _, err := Run(ctx, "docker", "run", "-d", "--name", RegistryContainer, "--label", ContainerLabel+"=1",
		"--network", KindNetwork, "--network-alias", RegistryAlias, "-p", "127.0.0.1::5000",
		"-v", dir+":/etc/registry:ro", ref); err != nil {
		return err
	}
	out, err := Run(ctx, "docker", "port", RegistryContainer, "5000/tcp")
	if err != nil {
		return err
	}
	e.RegistryHostPort = strings.TrimSpace(strings.Split(strings.TrimSpace(out), "\n")[0])
	if err := e.Save(); err != nil {
		return err
	}
	want := http.StatusUnauthorized
	if e.LocalEphemeral {
		want = http.StatusOK
	}
	// A registry that stopped (a bad config) will not answer: stop waiting.
	if err := Wait(ctx, 30*time.Second, 500*time.Millisecond, "the registry", func(ctx context.Context) (bool, error) {
		if err := checkRunning(ctx, RegistryContainer); err != nil {
			return false, err
		}
		status, err := httpStatus(ctx, "http://"+e.RegistryHostPort+"/v2/")
		return status == want, err
	}); err != nil {
		return withContainerLog(ctx, RegistryContainer, err)
	}
	st, err := os.Stat(filepath.Join(e.Guest, "disk.raw"))
	if err != nil {
		return err
	}
	_, err = Cmd{
		Name: "oras",
		Args: []string{"push", "--plain-http", "--username", RegistryUser, "--password-stdin",
			"--artifact-type", DiskArtifactType,
			"--annotation", VirtualSizeAnnotation + "=" + strconv.FormatInt(st.Size(), 10),
			e.RegistryHostPort + "/" + GuestRepo + ":" + GuestTag, "disk.raw:" + DiskRawMediaType},
		Dir:   e.Guest,
		Stdin: strings.NewReader(e.RegistryPassword),
	}.Run(ctx)
	return err
}

func httpStatus(ctx context.Context, url string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

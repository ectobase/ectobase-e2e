// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestHtpasswd(t *testing.T) {
	line, err := Htpasswd("e2e", "pw")
	if err != nil {
		t.Fatal(err)
	}
	user, hash, ok := strings.Cut(strings.TrimSuffix(line, "\n"), ":")
	if !ok || user != "e2e" || !strings.HasPrefix(hash, "$2") {
		t.Fatalf("Htpasswd = %q; want e2e:<bcrypt hash>", line)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("pw")); err != nil {
		t.Errorf("the hash does not match the password: %v", err)
	}
}

func TestDockerConfigJSON(t *testing.T) {
	b, err := DockerConfigJSON("registry.e2e:5000", "e2e", "pw")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Auths map[string]struct{ Username, Password, Auth string } `json:"auths"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	a := cfg.Auths["registry.e2e:5000"]
	if a.Username != "e2e" || a.Password != "pw" || a.Auth != base64.StdEncoding.EncodeToString([]byte("e2e:pw")) {
		t.Errorf("auths = %+v", cfg.Auths)
	}
}

func TestGuestReference(t *testing.T) {
	if got := GuestReference(); got != "registry.e2e:5000/e2e/guest:v1" {
		t.Errorf("GuestReference() = %q", got)
	}
}

func TestRegistryConfig(t *testing.T) {
	c := registryConfig("0123abcd", false)
	for _, want := range []string{"\nhttp:\n  addr: 0.0.0.0:5000\n  secret: 0123abcd\n", "    path: /etc/registry/htpasswd\n"} {
		if !strings.Contains(c, want) {
			t.Errorf("registryConfig lacks %q:\n%s", want, c)
		}
	}
	if c := registryConfig("0123abcd", true); strings.Contains(c, "auth") || !strings.HasSuffix(c, "secret: 0123abcd\n") {
		t.Errorf("an open registry's configuration:\n%s", c)
	}
}

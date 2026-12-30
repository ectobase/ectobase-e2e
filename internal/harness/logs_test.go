// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWithoutCredentials(t *testing.T) {
	const key = "AQBx0XtnAAAAABAAq3v2m1ZfJw0o8k9y5LxQ+w=="
	inYAML := base64.StdEncoding.EncodeToString([]byte(key))
	for name, out := range map[string]string{
		"ceph auth ls":     "client.ecto-1.2\n\tkey: " + key + "\n\tcaps: [mon] profile rbd\n",
		"a keyring":        "[client.ectobase]\n\tkey = " + key + "\n",
		"krbd's options":   "10.0.0.2:6789 name=ecto-1.2,key=" + key + " ectobase image -\n",
		"a grant":          "status:\n  authorization:\n    credential: " + inYAML + "\n    generation: 3\n",
		"a grant as JSON":  `{"authorization":{"credential":"` + inYAML + `","generation":3}}`,
		"a key in a log":   "the mapping with " + key + " failed\n",
		"a longer cephx 2": "\tkey: AgAAAGh1dGU" + key + "\n",
	} {
		got := withoutCredentials(out)
		if strings.Contains(got, key) || strings.Contains(got, inYAML) || !strings.Contains(got, "(removed)") {
			t.Errorf("%s: %q", name, got)
		}
	}
	for _, out := range []string{
		"  credentialGeneration: 3\n",
		"  - key: ectobase.dev/host\n    operator: Exists\n",
		"[client.ectobase]\n\tcaps: [mon] profile rbd\n",
	} {
		if got := withoutCredentials(out); got != out {
			t.Errorf("%q became %q", out, got)
		}
	}
}

func TestMigrationEndpointRedaction(t *testing.T) {
	const token = "abc-DEF_0123456789abc-DEF_0123456789abc-DEF_0"
	const endpoint = "ch-migrate://[2001:db8::1]:7461/" + token + "?guest=golden&relay=3"
	const redacted = "ch-migrate://[2001:db8::1]:7461/(removed)?guest=golden&relay=3"
	for name, input := range map[string]string{
		"YAML": "status:\n  endpoint: " + endpoint + "\n",
		"JSON": `{"endpoint":"` + endpoint + `"}`,
		"log":  "failed to reach '" + endpoint + "'",
	} {
		if got, want := withoutCredentials(input), strings.ReplaceAll(input, endpoint, redacted); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
	for _, text := range []string{"ch-migrate://host/", "https://registry.example/disk:v1"} {
		if got := withoutCredentials(text); got != text {
			t.Errorf("unrelated text %q became %q", text, got)
		}
	}
}

func TestSaveLogPrivateAndRedactsErrors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := secureLogDir(dir); err != nil {
		t.Fatal(err)
	}
	if stat, err := os.Stat(dir); err != nil || stat.Mode().Perm() != 0o700 {
		t.Fatalf("diagnostic directory mode: %v, %v", stat, err)
	}
	path := filepath.Join(dir, "machines.yaml")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	const token = "abc-DEF_0123456789abc-DEF_0123456789abc-DEF_0"
	const endpoint = "ch-migrate://host:7461/" + token + "?guest=golden&relay=3"
	if err := saveLog(dir, "machines.yaml", "endpoint: "+endpoint, errors.New("failed: "+endpoint)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), token) || strings.Count(string(data), "(removed)?guest=golden&relay=3") != 2 || !strings.Contains(string(data), "ERROR: failed:") {
		t.Fatalf("credential in diagnostic or error not scrubbed: %q", data)
	}
	if stat, err := os.Stat(path); err != nil || stat.Mode().Perm() != 0o600 {
		t.Fatalf("diagnostic file mode: %v, %v", stat, err)
	}
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ectobase/ectobase-e2e/internal/kubeconfig"
)

const ownConfig = `apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://work.example # mine
  name: work
users: []
contexts:
- context:
    cluster: work
    user: me
  name: work
current-context: work
`

// TestContexts: make demo-up and demo-down on a kubeconfig that has something else.
func TestContexts(t *testing.T) {
	e, err := NewEnv(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{e.Kubeconfig(), e.CellAdminKubeconfig(CellA), e.CellAdminKubeconfig(CellB)} {
		// As kind and the harness write them: one context with everything in it.
		config := "apiVersion: v1\nkind: Config\ncurrent-context: x\ncontexts:\n- {name: x, context: {cluster: c, user: u}}\n" +
			"clusters:\n- {name: c, cluster: {server: \"https://" + filepath.Base(f) + "\", certificate-authority-data: Y2E=}}\n" +
			"users:\n- {name: u, user: {client-certificate-data: Y2VydA==, client-key-data: a2V5}}\n"
		if err := os.WriteFile(f, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, []byte(ownConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", file)
	files, err := kubeconfig.Files()
	if err != nil {
		t.Fatal(err)
	}
	// Twice, as after a second make demo-up.
	for range 2 {
		if got, err := e.AddContexts(files); err != nil || got != file {
			t.Fatalf("%s, %v", got, err)
		}
		got, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"current-context: ectobase-demo\n", "https://" + Cluster + ".kubeconfig\n", "name: ectobase-demo-cell-a\n", "name: ectobase-demo-cell-b\n",
			"namespace: e2e\n", "https://cell-b-admin.kubeconfig\n", "https://work.example # mine\n"} {
			if !strings.Contains(string(got), want) {
				t.Errorf("there is no %q in\n%s", want, got)
			}
		}
	}
	for range 2 {
		if err := RemoveContexts(e.Repo); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != ownConfig {
			t.Errorf("%v, and it is\n%s", err, got)
		}
	}
}

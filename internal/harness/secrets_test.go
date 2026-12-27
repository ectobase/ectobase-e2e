// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestRandomPassword(t *testing.T) {
	a, b := RandomPassword(), RandomPassword()
	if len(a) != 32 || a == b || strings.Trim(a, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") != "" {
		t.Errorf("RandomPassword = %q, %q; want two different 32-character alphanumeric strings", a, b)
	}
}

func TestCellKubeconfig(t *testing.T) {
	files := map[string][]byte{"ca.crt": []byte("CA"), "admin.crt": []byte("CRT"), "admin.key": []byte("KEY")}
	kc := string(CellKubeconfig("cell-a", "https://172.18.0.2:30443", files, "admin"))
	for _, want := range []string{
		"server: https://172.18.0.2:30443",
		"certificate-authority-data: " + base64.StdEncoding.EncodeToString([]byte("CA")),
		"client-certificate-data: " + base64.StdEncoding.EncodeToString([]byte("CRT")),
		"client-key-data: " + base64.StdEncoding.EncodeToString([]byte("KEY")),
		"current-context: cell-a",
		"context: {cluster: cell-a, user: cell-a-admin, namespace: e2e}",
	} {
		if !strings.Contains(kc, want) {
			t.Errorf("the cell kubeconfig lacks %q:\n%s", want, kc)
		}
	}
}

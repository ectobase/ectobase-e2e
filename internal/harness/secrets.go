// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
)

// Apply applies manifest (YAML or JSON) server-side as the suite's field
// manager.
func (e *Env) Apply(ctx context.Context, manifest []byte) error {
	_, err := e.KubectlStdin(ctx, bytes.NewReader(manifest), "apply", "--server-side", "--force-conflicts", "--field-manager=ectobase-e2e", "-f", "-")
	return err
}

// EnsureNamespace makes the namespace ns.
func (e *Env) EnsureNamespace(ctx context.Context, ns string) error {
	b, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": ns}})
	if err != nil {
		return err
	}
	return e.Apply(ctx, b)
}

// ApplySecret makes (or replaces) the Secret ns/name of type typ with data.
// The data never appears on a command line.
func (e *Env) ApplySecret(ctx context.Context, ns, name, typ string, data map[string][]byte) error {
	b, err := json.Marshal(map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata":   map[string]any{"name": name, "namespace": ns},
		"type":       typ,
		"data":       data,
	})
	if err != nil {
		return err
	}
	return e.Apply(ctx, b)
}

// RandomPassword is 32 random letters and digits (what provider-evpn's
// chart generates for its BGP passwords).
func RandomPassword() string {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 32)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		b[i] = letters[n.Int64()]
	}
	return string(b)
}

// CellKubeconfig is a kubeconfig for cell's cell-apiserver at server with who's client
// certificate: secret is the data of its Secret, as cert-manager fills it (tls.crt,
// tls.key, and the cell's CA as ca.crt). Its context, cluster and user are named after the
// cell, so that it can stand beside central's in one KUBECONFIG.
func CellKubeconfig(cell, server, who string, secret map[string][]byte) []byte {
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Appendf(nil, `apiVersion: v1
kind: Config
clusters:
  - name: %[1]s
    cluster:
      server: %[2]s
      certificate-authority-data: %[3]s
users:
  - name: %[1]s-%[4]s
    user:
      client-certificate-data: %[5]s
      client-key-data: %[6]s
contexts:
  - name: %[1]s
    context: {cluster: %[1]s, user: %[1]s-%[4]s, namespace: %[7]s}
current-context: %[1]s
`, cell, server, b64(secret["ca.crt"]), who, b64(secret["tls.crt"]), b64(secret["tls.key"]), TenantNamespace)
}

// CellApply applies manifest server-side through cell c's cell-apiserver
// as the cell admin.
func (e *Env) CellApply(ctx context.Context, c *Cell, manifest []byte) error {
	_, err := Cmd{Name: "kubectl", Args: []string{"--kubeconfig", e.CellAdminKubeconfig(c),
		"apply", "--server-side", "--force-conflicts", "--field-manager=ectobase-e2e", "-f", "-"}, Stdin: bytes.NewReader(manifest)}.Run(ctx)
	return err
}

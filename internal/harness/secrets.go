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
	"strings"
)

// Apply applies manifest (YAML or JSON) server-side as the suite's field
// manager.
func (e *Env) Apply(ctx context.Context, cluster string, manifest []byte) error {
	_, err := e.KubectlStdin(ctx, cluster, bytes.NewReader(manifest), "apply", "--server-side", "--force-conflicts", "--field-manager=ectobase-e2e", "-f", "-")
	return err
}

// EnsureNamespace makes the namespace ns.
func (e *Env) EnsureNamespace(ctx context.Context, cluster, ns string) error {
	b, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": ns}})
	if err != nil {
		return err
	}
	return e.Apply(ctx, cluster, b)
}

// ApplySecret makes (or replaces) the Secret ns/name of type typ with data.
// The data never appears on a command line.
func (e *Env) ApplySecret(ctx context.Context, cluster, ns, name, typ string, data map[string][]byte) error {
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
	return e.Apply(ctx, cluster, b)
}

// InternalServer is the server of `kind get kubeconfig --internal`: the
// control plane by its container name, which the other clusters' pods
// resolve through Docker's DNS.
func InternalServer(kubeconfig string) (string, error) {
	for _, line := range strings.Split(kubeconfig, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "server:"); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("no server in the kubeconfig")
}

// BrokerKubeconfig is the kubeconfig a broker in a pool cluster reaches
// central with: its Secret's token and CA, mounted at /etc/ectobase/central
// (core's chart; docs/deployment.md, Brokers). client-go re-reads the
// token file.
func BrokerKubeconfig(server string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
  - name: central
    cluster:
      server: %s
      certificate-authority: /etc/ectobase/central/ca.crt
users:
  - name: broker
    user:
      tokenFile: /etc/ectobase/central/token
contexts:
  - name: central
    context: {cluster: central, user: broker}
current-context: central
`, server)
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

// CellKubeconfig is a kubeconfig for the cell-apiserver at server with the
// client certificate <who>.crt/<who>.key of a CellPKI (files), the CA and
// the credentials embedded.
func CellKubeconfig(server string, files map[string][]byte, who string) []byte {
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Appendf(nil, `apiVersion: v1
kind: Config
clusters:
  - name: cell
    cluster:
      server: %s
      certificate-authority-data: %s
users:
  - name: %s
    user:
      client-certificate-data: %s
      client-key-data: %s
contexts:
  - name: cell
    context: {cluster: cell, user: %s}
current-context: cell
`, server, b64(files["ca.crt"]), who, b64(files[who+".crt"]), b64(files[who+".key"]), who)
}

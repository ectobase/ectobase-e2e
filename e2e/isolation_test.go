// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testCellIsolation: a cell cannot read or write the other cell's or
// central's private objects. vm-a and vm-b run on pool-a (cell-a); cell-b
// runs nothing. The network part, that a cell's pods reach neither the
// other cell's cell-apiserver nor central's in-cluster endpoints, is the
// Environment scenario's (cellEgress).
//   - A cell-apiserver authenticates only its own cell's certificates:
//     cell-a's admin and host certificates, presented to cell-b's
//     cell-apiserver (trusting its serving certificate), are Unauthorized,
//     and the other way round.
//   - In central, each cell's principal (the ServiceAccount
//     ectobase-cells/<cell>, with a token of its own, as its broker's
//     credential agent gets) reads its own ComputeCell and MachinePool and
//     the instance copies of its own pool, and nothing else: the other
//     cell's ComputeCell, MachinePool and heartbeat Lease, the tenant's
//     Machines, Volumes and Fences, central's Secrets and the other pool's
//     instances are denied; vm-a's instance does not exist for cell-b. It
//     can neither change the other cell's ComputeCell nor delete or
//     create instances.
func testCellIsolation(t *testing.T) {
	for _, c := range harness.Cells {
		for _, o := range harness.Cells {
			if o == c {
				continue
			}
			for who, kubeconfig := range map[string]string{
				c.Name + "'s admin":  env.CellAdminKubeconfig(c),
				"host " + c.Hosts[0]: env.HypervisorKubeconfig(c.Hosts[0]),
			} {
				cross := crossCellKubeconfig(t, kubeconfig, o)
				_, err := harness.Run(ctx, "kubectl", "--kubeconfig", cross, "get", harness.ResHost)
				unauthorized(t, err, fmt.Sprintf("%s's certificate at %s's cell-apiserver", who, o.Name))
			}
		}
	}

	a := machine(t, vmA)
	inst := fmt.Sprintf("%s.e%d", vmA, a.Status.Epoch)
	if _, err := asCell(t, harness.CellA, "-n", ns, "get", harness.ResMachineInstance, inst); err != nil {
		t.Fatalf("cell-a's principal reading its own pool's instance %s: %v", inst, err)
	}
	for _, c := range harness.Cells {
		o := otherCell(c)
		if out, err := asCell(t, c, "get", harness.ResComputeCell, c.Name); err != nil {
			t.Fatalf("%s's principal reading its own ComputeCell: %v\n%s", c.Name, err, out)
		}
		if out, err := asCell(t, c, "get", harness.ResMachinePool, c.Pool); err != nil {
			t.Fatalf("%s's principal reading its own MachinePool: %v\n%s", c.Name, err, out)
		}
		if out, err := asCell(t, c, "-n", ns, "get", harness.ResMachineInstance, "-l", "runtime.ectobase.dev/pool="+c.Pool); err != nil {
			t.Fatalf("%s's principal listing its own pool's instances: %v\n%s", c.Name, err, out)
		}
		for what, args := range map[string][]string{
			"the other ComputeCell " + o.Name:         {"get", harness.ResComputeCell, o.Name},
			"every ComputeCell":                       {"get", harness.ResComputeCell},
			"the other MachinePool " + o.Pool:         {"get", harness.ResMachinePool, o.Pool},
			"the other cell's heartbeat Lease":        {"-n", harness.CellNamespace, "get", harness.ResLease, harness.CellLease(o.Name)},
			"the tenant's Machines":                   {"-n", ns, "get", harness.ResMachine},
			"the tenant's Volumes":                    {"-n", ns, "get", harness.ResVolume},
			"the tenant's Fences":                     {"-n", ns, "get", harness.ResFence},
			"central's Secrets":                       {"-n", harness.SystemNamespace, "get", "secrets"},
			"every instance, unselected":              {"-n", ns, "get", harness.ResMachineInstance},
			"the other pool's instances":              {"-n", ns, "get", harness.ResMachineInstance, "-l", "runtime.ectobase.dev/pool=" + o.Pool},
			"the other ComputeCell's labels, patched": {"label", harness.ResComputeCell, o.Name, "e2e.ectobase.dev/isolation=breach"},
		} {
			_, err := asCell(t, c, args...)
			refused(t, err, "Forbidden", fmt.Sprintf("%s's principal: %s", c.Name, what))
		}
	}
	_, err := asCell(t, harness.CellA, "-n", ns, "delete", harness.ResMachineInstance, inst, "--wait=false")
	refused(t, err, "Forbidden", "cell-a's principal deleting its own pool's instance "+inst)
	_, err = asCell(t, harness.CellB, "-n", ns, "get", harness.ResMachineInstance, inst)
	refused(t, err, "NotFound", "cell-b's principal reading cell-a's instance "+inst)
	_, err = asCell(t, harness.CellB, "-n", ns, "delete", harness.ResMachineInstance, inst, "--wait=false")
	if err == nil {
		t.Fatalf("cell-b's principal deleted cell-a's instance %s", inst)
	}
	if s := harness.Stderr(err); !strings.Contains(s, "(NotFound)") && !strings.Contains(s, "(Forbidden)") {
		t.Fatalf("cell-b's principal deleting cell-a's instance %s: %v; want NotFound or Forbidden", inst, err)
	}
}

// otherCell is the suite's other cell.
func otherCell(c *harness.Cell) *harness.Cell {
	if c == harness.CellA {
		return harness.CellB
	}
	return harness.CellA
}

// asCell runs kubectl against central as cell c's principal, the
// ServiceAccount ectobase-cells/<cell>, with a short-lived token of it (its
// UID in the token, as the broker's own), over central's external
// endpoint's CA: nothing else authenticates the request.
func asCell(t *testing.T, c *harness.Cell, args ...string) (string, error) {
	t.Helper()
	token := strings.TrimSpace(kubectl(t, "-n", harness.CellNamespace, "create", "token", c.Name, "--duration=10m"))
	server := strings.TrimSpace(kubectl(t, "config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}"))
	ca := filepath.Join(t.TempDir(), "ca.crt")
	caData := kubectl(t, "config", "view", "--raw", "--minify", "-o", "jsonpath={.clusters[0].cluster.certificate-authority-data}")
	if err := writeBase64(ca, caData); err != nil {
		t.Fatal(err)
	}
	return harness.Run(ctx, "kubectl", append([]string{"--kubeconfig", os.DevNull, "--server", server,
		"--certificate-authority", ca, "--token", token}, args...)...)
}

// crossCellKubeconfig is a kubeconfig with the client certificate of the
// kubeconfig from (a cell's) and cell to's server and CA: it trusts to's
// serving certificate, so that what to's cell-apiserver answers is its
// authentication's.
func crossCellKubeconfig(t *testing.T, from string, to *harness.Cell) string {
	t.Helper()
	view := func(kubeconfig, path string) string {
		out, err := harness.Run(ctx, "kubectl", "--kubeconfig", kubeconfig, "config", "view", "--raw", "--minify", "-o", "jsonpath="+path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	toConfig := env.CellAdminKubeconfig(to)
	body := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
  - name: to
    cluster:
      server: %s
      certificate-authority-data: %s
users:
  - name: from
    user:
      client-certificate-data: %s
      client-key-data: %s
contexts:
  - name: cross
    context: {cluster: to, user: from}
current-context: cross
`, view(toConfig, "{.clusters[0].cluster.server}"), view(toConfig, "{.clusters[0].cluster.certificate-authority-data}"),
		view(from, "{.users[0].user.client-certificate-data}"), view(from, "{.users[0].user.client-key-data}"))
	p := filepath.Join(t.TempDir(), "cross.kubeconfig")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// unauthorized fails unless err is kubectl's answer to a request the
// server did not authenticate.
func unauthorized(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s was served; want Unauthorized", what)
	}
	// kubectl says 401 as "You must be logged in to the server (…)".
	if s := harness.Stderr(err); !strings.Contains(s, "Unauthorized") && !strings.Contains(s, "You must be logged in to the server") {
		t.Fatalf("%s: %v; want Unauthorized", what, err)
	}
}

// writeBase64 writes the base64 data b64 decoded to path.
func writeBase64(path, b64 string) error {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

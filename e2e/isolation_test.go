// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testCellIsolation: a cell cannot read or write the other cell's or
// central's private objects. vm-a and vm-b run on cell-a; cell-b runs
// nothing. The network part, that a cell's pods reach neither the other
// cell's cell-apiserver nor central's in-cluster endpoints, is the
// Environment scenario's (cellEgress).
//   - A cell-apiserver authenticates only its own cell's certificates:
//     cell-a's admin and host certificates, presented to cell-b's
//     cell-apiserver (trusting its serving certificate), are Unauthorized,
//     and the other way round.
//   - In central, each cell's principal (with the certificate its agent
//     uses, read from the cell agent's Secret) reads its own ComputeCell, and the instance
//     copies and Fences of its own cell's assignments, and nothing else: the other cell's
//     ComputeCell and heartbeat Lease, the tenant's Machines and Volumes, any other
//     Fence, central's Secrets and the other cell's instances are
//     denied; vm-a's assignment does not exist for cell-b. It can neither
//     change the other cell's ComputeCell nor delete or create
//     instances.
//   - The assignment: vm-a's grants in central do not exist for cell-b,
//     which cannot patch them. No cell writes the status of a grant in central, not
//     even of its own: which host has what stays in the cell. cell-a moves neither its
//     instance nor a grant to cell-b, and writes cell-b's heartbeat Lease no more than
//     cell-b's objects.
//   - A tenant's user opens the console of its VM through central (consoleOfTenant).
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
		t.Fatalf("cell-a's principal reading its own cell's instance %s: %v", inst, err)
	}
	for _, c := range harness.Cells {
		o := otherCell(c)
		if out, err := asCell(t, c, "get", harness.ResComputeCell, c.Name); err != nil {
			t.Fatalf("%s's principal reading its own ComputeCell: %v\n%s", c.Name, err, out)
		}
		if out, err := asCell(t, c, "-n", ns, "get", harness.ResMachineInstance, "-l", "runtime.ectobase.dev/cell="+c.Name); err != nil {
			t.Fatalf("%s's principal listing its own cell's instances: %v\n%s", c.Name, err, out)
		}
		if out, err := asCell(t, c, "-n", ns, "get", harness.ResFence, "-l", "cell.runtime.ectobase.dev/"+c.Name); err != nil {
			t.Fatalf("%s's principal listing the Fences of its own cell's assignments: %v\n%s", c.Name, err, out)
		}
		for what, args := range map[string][]string{
			"the other ComputeCell " + o.Name:         {"get", harness.ResComputeCell, o.Name},
			"every ComputeCell":                       {"get", harness.ResComputeCell},
			"the other cell's heartbeat Lease":        {"-n", harness.CellNamespace, "get", harness.ResLease, harness.CellLease(o.Name)},
			"the tenant's Machines":                   {"-n", ns, "get", harness.ResMachine},
			"the tenant's Volumes":                    {"-n", ns, "get", harness.ResVolume},
			"every Fence, unselected":                 {"-n", ns, "get", harness.ResFence},
			"the Fences of the other cell":            {"-n", ns, "get", harness.ResFence, "-l", "cell.runtime.ectobase.dev/" + o.Name},
			"central's Secrets":                       {"-n", harness.SystemNamespace, "get", "secrets"},
			"every instance, unselected":              {"-n", ns, "get", harness.ResMachineInstance},
			"the other cell's instances":              {"-n", ns, "get", harness.ResMachineInstance, "-l", "runtime.ectobase.dev/cell=" + o.Name},
			"the other ComputeCell's labels, patched": {"label", harness.ResComputeCell, o.Name, "e2e.ectobase.dev/isolation=breach"},
		} {
			_, err := asCell(t, c, args...)
			refused(t, err, "Forbidden", fmt.Sprintf("%s's principal: %s", c.Name, what))
		}
	}
	_, err := asCell(t, harness.CellA, "-n", ns, "delete", harness.ResMachineInstance, inst, "--wait=false")
	refused(t, err, "Forbidden", "cell-a's principal deleting its own cell's instance "+inst)
	_, err = asCell(t, harness.CellB, "-n", ns, "get", harness.ResMachineInstance, inst)
	refused(t, err, "NotFound", "cell-b's principal reading cell-a's instance "+inst)
	_, err = asCell(t, harness.CellB, "-n", ns, "delete", harness.ResMachineInstance, inst, "--wait=false")
	if err == nil {
		t.Fatalf("cell-b's principal deleted cell-a's instance %s", inst)
	}
	if s := harness.Stderr(err); !strings.Contains(s, "(NotFound)") && !strings.Contains(s, "(Forbidden)") {
		t.Fatalf("cell-b's principal deleting cell-a's instance %s: %v; want NotFound or Forbidden", inst, err)
	}

	// The assignment
	// (https://ectobase.dev/how-it-works/lifecycle/#which-record-says-what): vm-a's
	// grants are cell-a's alone, and no cell changes what central committed.
	grants := grantsOfInstance(t, inst)
	if !slices.ContainsFunc(grants, func(g string) bool { return strings.HasPrefix(g, harness.ResVolumeAttachment+"/") }) {
		t.Fatalf("%s has no VolumeAttachment in central: %v", inst, grants)
	}
	for _, g := range grants {
		if out, err := asCell(t, harness.CellA, "-n", ns, "get", g); err != nil {
			t.Fatalf("cell-a's principal reading its own grant %s: %v\n%s", g, err, out)
		}
		_, err := asCell(t, harness.CellB, "-n", ns, "get", g)
		refused(t, err, "NotFound", "cell-b's principal reading cell-a's grant "+g)
		_, err = asCell(t, harness.CellB, "-n", ns, "patch", g, "--type=merge", "-p", `{"metadata":{"finalizers":["e2e.ectobase.dev/breach"]}}`)
		refused(t, err, "NotFound", "cell-b's principal patching cell-a's grant "+g)
		_, err = asCell(t, harness.CellA, "-n", ns, "patch", g, "--type=merge", "-p",
			fmt.Sprintf(`{"spec":{"cellRef":{"name":%q,"uid":%q}}}`, harness.CellB.Name, computeCell(t, harness.CellB).Metadata.UID))
		refusedAny(t, err, "cell-a's principal moving its grant "+g+" to cell-b", "Forbidden", "Invalid")
	}
	breach := computeCell(t, harness.CellB).Metadata.UID // any UID does
	hostBinding := fmt.Sprintf(`"hostBinding":{"revision":99,"hostRef":{"name":%q,"uid":%q},"instanceUID":%q,"machineEpoch":%d}`,
		harness.CellB.Hosts[0], breach, breach, a.Status.Epoch)
	for _, g := range grants {
		// What the cell of a run records on its own grants.
		status := hostBinding
		if strings.HasPrefix(g, harness.ResNetworkAttachment+"/") {
			status += `,"binding":{"data":"YnJlYWNo","epoch":1}`
		}
		for _, c := range harness.Cells {
			_, err := asCell(t, c, "-n", ns, "patch", g, "--subresource=status", "--type=merge", "-p", `{"status":{`+status+`}}`)
			refused(t, err, "Forbidden", c.Name+"'s principal binding cell-a's grant "+g+" in central")
		}
	}
	if out, err := asCell(t, harness.CellB, "-n", ns, "get", harness.ResVolumeAttachment, "-l", "runtime.ectobase.dev/cell="+harness.CellB.Name, "-o", "name"); err != nil {
		t.Fatalf("cell-b's principal listing its own cell's VolumeAttachments: %v\n%s", err, out)
	} else if strings.Contains(out, inst) {
		t.Fatalf("cell-b's own list shows cell-a's grants of %s:\n%s", inst, out)
	}
	_, err = asCell(t, harness.CellA, "-n", ns, "patch", harness.ResMachineInstance, inst, "--type=merge", "-p",
		fmt.Sprintf(`{"spec":{"cellRef":{"name":%q,"uid":%q}}}`, harness.CellB.Name, computeCell(t, harness.CellB).Metadata.UID))
	refused(t, err, "Forbidden", "cell-a's principal moving its instance "+inst+" to cell-b")
	if out, err := asCell(t, harness.CellA, "-n", harness.CellNamespace, "get", harness.ResLease, harness.CellLease(harness.CellA.Name)); err != nil {
		t.Fatalf("cell-a's principal reading its own heartbeat Lease: %v\n%s", err, out)
	}
	_, err = asCell(t, harness.CellA, "-n", harness.CellNamespace, "annotate", harness.ResLease, harness.CellLease(harness.CellB.Name), "e2e.ectobase.dev/probe=1", "--overwrite")
	refused(t, err, "Forbidden", "cell-a's principal writing cell-b's heartbeat Lease")

	consoleOfTenant(t)
}

// grantsOfInstance are the grants of instance inst in central, as
// <resource>/<name> (VolumeAttachments and NetworkAttachments).
func grantsOfInstance(t *testing.T, inst string) []string {
	t.Helper()
	var out []string
	for _, res := range []string{harness.ResVolumeAttachment, harness.ResNetworkAttachment} {
		names := kubectl(t, "-n", ns, "get", res, "-o", `jsonpath={range .items[?(@.spec.instanceName=="`+inst+`")]}{.metadata.name}{"\n"}{end}`)
		for n := range strings.FieldsSeq(names) {
			out = append(out, res+"/"+n)
		}
	}
	return out
}

// refusedAny fails unless err is kubectl's answer from the server with one
// of reasons.
func refusedAny(t *testing.T, err error, what string, reasons ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s succeeded; want one of %v", what, reasons)
	}
	s := harness.Stderr(err)
	for _, r := range reasons {
		// kubectl prints a 422 as "<Kind> \"<name>\" is invalid: …".
		if strings.Contains(s, "Error from server ("+r+")") || (r == "Invalid" && strings.Contains(s, "\" is invalid: ")) {
			return
		}
	}
	t.Fatalf("%s: %v; want one of %v", what, err, reasons)
}

// otherCell is the suite's other cell.
func otherCell(c *harness.Cell) *harness.Cell {
	if c == harness.CellA {
		return harness.CellB
	}
	return harness.CellA
}

// asCell runs kubectl against central as cell c's principal, with the very
// certificate c's agent authenticates with (harness.CellCertificate): nothing
// else authenticates the request.
func asCell(t *testing.T, c *harness.Cell, args ...string) (string, error) {
	t.Helper()
	crt, key, err := env.CellCertificate(ctx, c)
	if err != nil {
		t.Fatalf("reading %s's certificate for central: %v", c.Name, err)
	}
	return harness.Run(ctx, "kubectl", append([]string{"--kubeconfig", centralKubeconfig(t, c.Name, "client-certificate-data: "+crt, "client-key-data: "+key)}, args...)...)
}

// centralKubeconfig is a kubeconfig for central of a user with credentials, the lines of
// its entry. It is in the test's temporary directory (0600): they never go into a command
// line or a log.
func centralKubeconfig(t *testing.T, user string, credentials ...string) string {
	t.Helper()
	server := strings.TrimSpace(kubectl(t, "config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}"))
	caData := strings.TrimSpace(kubectl(t, "config", "view", "--raw", "--minify", "-o", "jsonpath={.clusters[0].cluster.certificate-authority-data}"))
	body := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
  - name: central
    cluster:
      server: %s
      certificate-authority-data: %s
users:
  - name: %s
    user:
      %s
contexts:
  - name: principal
    context: {cluster: central, user: %s}
current-context: principal
`, server, caData, user, strings.Join(credentials, "\n      "), user)
	p := filepath.Join(t.TempDir(), user+".kubeconfig")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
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

// isolatedMigratedGrants checks the assignment across vm-a's move from
// cell-a (instance before, its grants oldGrants) to cell-b (instance
// after), as each cell's agent authenticates: the new instance and its
// grants are cell-b's and do not exist for cell-a; the obsolete ones never
// existed for cell-b, and once central retired them (they are gone from
// central) cell-a reaches them no more either.
func isolatedMigratedGrants(t *testing.T, before string, oldGrants []string, after string) {
	t.Helper()
	newGrants := grantsOfInstance(t, after)
	if len(newGrants) == 0 {
		t.Fatalf("%s has no grants in central", after)
	}
	for _, g := range append([]string{harness.ResMachineInstance + "/" + after}, newGrants...) {
		if out, err := asCell(t, harness.CellB, "-n", ns, "get", g); err != nil {
			t.Fatalf("cell-b's principal reading the migrated %s: %v\n%s", g, err, out)
		}
		_, err := asCell(t, harness.CellA, "-n", ns, "get", g)
		refused(t, err, "NotFound", "cell-a's principal reading the migrated "+g)
	}
	obsolete := append([]string{harness.ResMachineInstance + "/" + before}, oldGrants...)
	for _, g := range obsolete {
		_, err := asCell(t, harness.CellB, "-n", ns, "get", g)
		if err == nil || !harness.IsNotFound(err) {
			t.Fatalf("cell-b's principal reading cell-a's obsolete %s: %v; want NotFound", g, err)
		}
	}
	eventually(t, 5*time.Minute, "central to retire "+before+" and its grants", func() (bool, string, error) {
		for _, g := range obsolete {
			if _, err := env.Kubectl(ctx, "-n", ns, "get", g); err == nil {
				return false, g + " is still in central", nil
			} else if !harness.IsNotFound(err) {
				return false, "", err
			}
		}
		return true, "", nil
	})
	for _, g := range obsolete {
		_, err := asCell(t, harness.CellA, "-n", ns, "get", g)
		refused(t, err, "NotFound", "cell-a's principal reading its retired "+g)
	}
}

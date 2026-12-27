// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"slices"
	"strings"
	"testing"
)

// cert-manager comes before the charts, which need its API, and BuildAll builds it.
func TestCertManagerStep(t *testing.T) {
	var names []string
	for _, s := range UpSteps {
		names = append(names, s.Name)
	}
	if at := slices.Index(names, "cert-manager"); at < slices.Index(names, "network") || at > slices.Index(names, "charts") {
		t.Errorf("UpSteps = %v, want cert-manager between network and charts", names)
	}
	attrs := buildAttrs(Images)
	for _, a := range []string{CertManagerManifest, "image-cert-manager-controller", "image-cert-manager-cainjector", "image-cert-manager-webhook"} {
		if !slices.Contains(attrs, a) {
			t.Errorf("BuildAll does not build %s", a)
		}
	}
}

// A cell's admin is one by its group, for a year, from the CA of its own cell.
func TestCellAdminCertificate(t *testing.T) {
	got := string(cellAdminCertificate(CellB))
	for _, want := range []string{
		"\n  namespace: ectobase-cell-b\n",
		`organizations: ["ectobase:cell-admins"]`,
		"usages: [digital signature, client auth]",
		"\n  duration: 8760h0m0s\n",
		"issuerRef: {kind: Issuer, name: ectobase-cell-ca-a}",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the Certificate lacks %q:\n%s", want, got)
		}
	}
}

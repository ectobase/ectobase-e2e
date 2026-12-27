// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"slices"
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

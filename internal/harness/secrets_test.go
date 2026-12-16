// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"strings"
	"testing"
)

func TestInternalServer(t *testing.T) {
	kc := "apiVersion: v1\nclusters:\n- cluster:\n    certificate-authority-data: Zm9v\n    server: https://ectobase-central-control-plane:6443\n  name: kind-ectobase-central\n"
	if got, err := InternalServer(kc); err != nil || got != "https://ectobase-central-control-plane:6443" {
		t.Errorf("InternalServer = %q, %v", got, err)
	}
	if _, err := InternalServer("apiVersion: v1\n"); err == nil {
		t.Error("InternalServer of a kubeconfig without a server succeeded")
	}
}

func TestBrokerKubeconfig(t *testing.T) {
	kc := BrokerKubeconfig("https://ectobase-central-control-plane:6443")
	for _, want := range []string{
		"server: https://ectobase-central-control-plane:6443",
		"certificate-authority: /etc/ectobase/central/ca.crt",
		"tokenFile: /etc/ectobase/central/token",
		"current-context: central",
	} {
		if !strings.Contains(kc, want) {
			t.Errorf("the broker's kubeconfig lacks %q:\n%s", want, kc)
		}
	}
}

func TestRandomPassword(t *testing.T) {
	a, b := RandomPassword(), RandomPassword()
	if len(a) != 32 || a == b || strings.Trim(a, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") != "" {
		t.Errorf("RandomPassword = %q, %q; want two different 32-character alphanumeric strings", a, b)
	}
}

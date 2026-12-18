// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestBGPSecretsOf(t *testing.T) {
	central := bgpSecretsOf(CentralCluster, "c", "o")
	if len(central) != 2 || central["e2e-bgp-clients"] != "c" || central["e2e-bgp-originators"] != "o" {
		t.Errorf("central's BGP Secrets = %v; want both", central)
	}
	for _, c := range PoolClusters {
		// The agents never get the originators' password (evpn's trust model).
		if got := bgpSecretsOf(c, "c", "o"); len(got) != 1 || got["e2e-bgp-clients"] != "c" {
			t.Errorf("%s's BGP Secrets = %v; want only e2e-bgp-clients", c, got)
		}
	}
}

func TestBrokerTokenArgsMatchTheCertificates(t *testing.T) {
	if credentialLifetime != 7*24*time.Hour {
		t.Fatalf("credentialLifetime = %v; want 7 days", credentialLifetime)
	}
	args := brokerTokenArgs(ClusterPrefix + "pool-a")
	if !slices.Contains(args, "--duration=168h0m0s") || !slices.Contains(args, "ectobase-broker-pool-a") {
		t.Errorf("brokerTokenArgs = %v; want ectobase-broker-pool-a for 168h", args)
	}
}

func TestCellKubeconfig(t *testing.T) {
	files := map[string][]byte{"ca.crt": []byte("CA"), "admin.crt": []byte("CRT"), "admin.key": []byte("KEY")}
	kc := string(CellKubeconfig("https://172.18.0.2:30443", files, "admin"))
	for _, want := range []string{
		"server: https://172.18.0.2:30443",
		"certificate-authority-data: " + base64.StdEncoding.EncodeToString([]byte("CA")),
		"client-certificate-data: " + base64.StdEncoding.EncodeToString([]byte("CRT")),
		"client-key-data: " + base64.StdEncoding.EncodeToString([]byte("KEY")),
		"current-context: cell",
	} {
		if !strings.Contains(kc, want) {
			t.Errorf("the cell kubeconfig lacks %q:\n%s", want, kc)
		}
	}
}

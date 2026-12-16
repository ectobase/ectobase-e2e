// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"
)

func TestMigrationTLS(t *testing.T) {
	hosts := map[string]string{"ectobase-pool-a-worker": "172.18.0.3", "ectobase-pool-b-worker": "172.18.0.6"}
	files, err := MigrationTLS(hosts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1+2*len(hosts) {
		t.Fatalf("%d files, want ca.pem and a certificate and key per host", len(files))
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(files["ca.pem"]) {
		t.Fatal("ca.pem holds no certificate")
	}
	for node, ip := range hosts {
		pair, err := tls.X509KeyPair(files[node+".pem"], files[node+"-key.pem"])
		if err != nil {
			t.Fatalf("%s: %v", node, err)
		}
		block, _ := pem.Decode(files[node+".pem"])
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth} {
			if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
				t.Errorf("%s for usage %v: %v", node, usage, err)
			}
		}
		if err := cert.VerifyHostname(ip); err != nil {
			t.Errorf("%s: %v (the relay dials the advertise address, the node IP)", node, err)
		}
		if len(pair.Certificate) != 1 {
			t.Errorf("%s: %d certificates in the pair", node, len(pair.Certificate))
		}
	}
}

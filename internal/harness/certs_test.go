// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"slices"
	"testing"
	"time"
)

func TestCellPKI(t *testing.T) {
	now := time.Now()
	hosts := map[string][]string{"ectobase-cell-a-worker": {"172.18.0.3"}, "ectobase-cell-a-worker2": {"172.18.0.4"}}
	files, err := CellPKI(hosts, []string{"172.18.0.2"}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ca.crt", "serving.crt", "serving.key", "broker.crt", "broker.key", "scheduler.crt", "scheduler.key",
		"controller-manager.crt", "controller-manager.key", "admin.crt", "admin.key",
		"hypervisor-ectobase-cell-a-worker.crt", "hypervisor-ectobase-cell-a-worker.key",
		"hypervisor-ectobase-cell-a-worker2.crt", "hypervisor-ectobase-cell-a-worker2.key",
		"volumeplugin-ectobase-cell-a-worker.crt", "volumeplugin-ectobase-cell-a-worker.key",
		"volumeplugin-ectobase-cell-a-worker2.crt", "volumeplugin-ectobase-cell-a-worker2.key"} {
		if len(files[name]) == 0 {
			t.Errorf("missing %s", name)
		}
	}
	// CN/O as the cell authenticates them (cell-apiserver spec §4.1).
	w := assertSubject(t, files, "hypervisor-ectobase-cell-a-worker", "system:hypervisor:ectobase-cell-a-worker", "ectobase:hypervisors", x509.ExtKeyUsageClientAuth)
	w2 := assertSubject(t, files, "hypervisor-ectobase-cell-a-worker2", "system:hypervisor:ectobase-cell-a-worker2", "ectobase:hypervisors", x509.ExtKeyUsageClientAuth)
	// The three controller identities: CN = O, each its own (cell-controllers
	// spec §5.2, D-B1).
	assertSubject(t, files, "broker", "ectobase:cell-broker", "ectobase:cell-broker", x509.ExtKeyUsageClientAuth)
	assertSubject(t, files, "scheduler", "ectobase:cell-scheduler", "ectobase:cell-scheduler", x509.ExtKeyUsageClientAuth)
	assertSubject(t, files, "controller-manager", "ectobase:cell-controller-manager", "ectobase:cell-controller-manager", x509.ExtKeyUsageClientAuth)
	assertSubject(t, files, "admin", "e2e-cell-admin", "ectobase:cell-admins", x509.ExtKeyUsageClientAuth)
	// The providers that serve the cell directly (core docs/deployment.md, "Turning on
	// delegation").
	assertSubject(t, files, "provider-ceph", "system:provider:volumepool/ceph-a", "ectobase:cell-providers", x509.ExtKeyUsageClientAuth)
	assertSubject(t, files, "provider-evpn", "system:provider:evpn.ectobase.dev", "ectobase:cell-providers", x509.ExtKeyUsageClientAuth)
	// A volume plugin's signs statements and does nothing else: not even its
	// host's, and no server takes it for a client's (core docs/deployment.md).
	for h := range hosts {
		p := assertSubject(t, files, "volumeplugin-"+h, "system:volumeplugin:"+h, "ectobase:volume-plugins", x509.ExtKeyUsageCodeSigning)
		if !slices.Equal(p.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}) || len(p.IPAddresses)+len(p.DNSNames) > 0 {
			t.Errorf("%s is for the uses %v and names %v %v; want code signing alone, and no address", p.Subject.CommonName, p.ExtKeyUsage, p.IPAddresses, p.DNSNames)
		}
	}
	// A host's certificate names exactly its storage addresses (spec §4.2).
	for _, c := range []struct {
		cert *x509.Certificate
		want string
	}{{w, "172.18.0.3"}, {w2, "172.18.0.4"}} {
		if len(c.cert.IPAddresses) != 1 || !c.cert.IPAddresses[0].Equal(net.ParseIP(c.want)) {
			t.Errorf("%s names %v, want exactly %s", c.cert.Subject.CommonName, c.cert.IPAddresses, c.want)
		}
	}
	// The serving certificate: server auth, for the endpoint's IP.
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(files["ca.crt"])
	block, _ := pem.Decode(files["serving.crt"])
	serving, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serving.Verify(x509.VerifyOptions{Roots: roots, DNSName: "172.18.0.2", KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Errorf("the serving certificate for 172.18.0.2: %v", err)
	}
	if _, err := CellPKI(map[string][]string{"Not_A_Host": nil}, nil, now); err == nil {
		t.Error("a hypervisor certificate for an invalid host name")
	}
	if _, err := CellPKI(map[string][]string{"h": {"not-an-ip"}}, nil, now); err == nil {
		t.Error("a hypervisor certificate for a storage address that is no IP")
	}
}

// assertSubject checks name's certificate: its CN, its O exactly o, a
// matching key, and that it verifies against ca.crt for usage.
func assertSubject(t *testing.T, files map[string][]byte, name, cn, o string, usage x509.ExtKeyUsage) *x509.Certificate {
	t.Helper()
	if _, err := tls.X509KeyPair(files[name+".crt"], files[name+".key"]); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	block, _ := pem.Decode(files[name+".crt"])
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if cert.Subject.CommonName != cn || !slices.Equal(cert.Subject.Organization, []string{o}) {
		t.Errorf("%s: CN %q O %v, want %q [%q]", name, cert.Subject.CommonName, cert.Subject.Organization, cn, o)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(files["ca.crt"]) {
		t.Fatal("ca.crt holds no certificate")
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
		t.Errorf("%s for usage %v: %v", name, usage, err)
	}
	return cert
}

func TestMigrationTLS(t *testing.T) {
	hosts := map[string]string{"ectobase-e2e-worker2": "172.18.0.3", "ectobase-e2e-worker4": "172.18.0.6"}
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

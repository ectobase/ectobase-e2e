// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"time"
)

// credentialLifetime is how long the credentials Up makes stay valid: the
// migration certificates and the brokers' tokens. A kept environment
// (E2E_KEEP=1, make e2e-up) works that long.
const credentialLifetime = 7 * 24 * time.Hour

// MigrationTLS is the hosts' live-migration PKI as provider-cloud-
// hypervisor's chart takes it (machineruntime.migrationTLSSecret): one CA
// (ca.pem) and per host <node>.pem and <node>-key.pem, a certificate for
// server and client use whose SANs are the node's name and IP (the relay
// dials --migration-advertise, $(HOST_IP):7461). hosts maps node names to
// IPs. One CA for all pools: a cross-pool migration's relays trust each
// other.
func MigrationTLS(hosts map[string]string, now time.Time) (map[string][]byte, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "ectobase-e2e migration CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(credentialLifetime),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{"ca.pem": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})}
	for node, ip := range hosts {
		addr := net.ParseIP(ip)
		if addr == nil {
			return nil, fmt.Errorf("host %s: %q is no IP address", node, ip)
		}
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		tmpl := &x509.Certificate{
			SerialNumber: serial(),
			Subject:      pkix.Name{CommonName: node},
			DNSNames:     []string{node},
			IPAddresses:  []net.IP{addr},
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(credentialLifetime),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
		if err != nil {
			return nil, err
		}
		keyDER, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, err
		}
		files[node+".pem"] = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		files[node+"-key.pem"] = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	}
	return files, nil
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	return n
}

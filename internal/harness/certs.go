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
	"maps"
	"math/big"
	"net"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
)

// credentialLifetime is how long the cells' certificates stay valid, which Up
// makes; a broker renews its certificate for central itself. A kept environment
// (E2E_KEEP=1, make e2e-up) works that long.
const credentialLifetime = 7 * 24 * time.Hour

// MigrationTLS is the hosts' live-migration PKI as provider-cloud-
// hypervisor's chart takes it (machineruntime.migrationTLSSecret): one CA
// (ca.pem) and per host <node>.pem and <node>-key.pem, a certificate for
// server and client use whose SANs are the node's name and IP (the relay
// dials --migration-advertise, $(HOST_IP):7461). hosts maps node names to
// IPs. One CA for all cells: a cross-cell migration's relays trust each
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

// The cell identities (cell-apiserver spec §4.1, cell-controllers spec
// §5.2): user = CN, groups = O. The three controller identities are each
// CN = O (core policy.GroupCellBroker, GroupCellScheduler,
// GroupCellControllerManager); the shared ectobase:cell-controllers of
// before is refused.
const (
	hypervisorPrefix           = "system:hypervisor:"
	groupHypervisors           = "ectobase:hypervisors"
	volumePluginPrefix         = "system:volumeplugin:"
	groupVolumePlugins         = "ectobase:volume-plugins"
	groupCellBroker            = "ectobase:cell-broker"
	groupCellScheduler         = "ectobase:cell-scheduler"
	groupCellControllerManager = "ectobase:cell-controller-manager"
	groupCellProviders         = "ectobase:cell-providers"
	cellAdminUser              = "e2e-cell-admin"
	groupCellAdmins            = "ectobase:cell-admins"
)

// CellPKI issues one cell's certificates (cell-apiserver spec §5): a CA of
// its own (ca.crt), the cell-apiserver's serving certificate for ips
// (serving.crt/.key), the three controller processes' (broker.*, scheduler.*,
// controller-manager.*), a cell admin's (admin.*), one for each provider that may
// serve the cell directly (cellProviders), and two certificates per host. hypervisor-<host>.* is the host's own: hosts maps
// each host to its storage addresses, which it names as IP SANs, the only
// addresses the cell lets the host report on its Host (spec §4.2).
// volumeplugin-<host>.* is its volume plugin's, which signs what the host says
// as it lets go of a volume (core docs/deployment.md, "Release statements"): it
// is for code signing alone, and a statement under any other certificate does
// not count. A host name must be a DNS-1123 label, the validation the cell
// applies to Hosts and hypervisor certificates (validation.IsDNS1123Label,
// which core's runtime.ValidateHostName is). Keys are PKCS#8.
func CellPKI(hosts map[string][]string, ips []string, now time.Time) (map[string][]byte, error) {
	for _, h := range slices.Sorted(maps.Keys(hosts)) {
		if errs := validation.IsDNS1123Label(h); len(errs) > 0 {
			return nil, fmt.Errorf("host %q: %s", h, strings.Join(errs, "; "))
		}
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "ectobase-e2e cell CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(credentialLifetime),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{"ca.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})}
	issue := func(name string, subject pkix.Name, usage x509.ExtKeyUsage, addrs []string) error {
		var sans []net.IP
		for _, a := range addrs {
			ip := net.ParseIP(a)
			if ip == nil {
				return fmt.Errorf("%s: %q is no IP address", name, a)
			}
			sans = append(sans, ip)
		}
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return err
		}
		tmpl := &x509.Certificate{
			SerialNumber: serial(),
			Subject:      subject,
			IPAddresses:  sans,
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(credentialLifetime),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{usage},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
		if err != nil {
			return err
		}
		keyDER, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return err
		}
		files[name+".crt"] = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		files[name+".key"] = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
		return nil
	}
	if err := issue("serving", pkix.Name{CommonName: "ectobase-cell-apiserver"}, x509.ExtKeyUsageServerAuth, ips); err != nil {
		return nil, err
	}
	for name, group := range map[string]string{"broker": groupCellBroker, "scheduler": groupCellScheduler, "controller-manager": groupCellControllerManager} {
		if err := issue(name, pkix.Name{CommonName: group, Organization: []string{group}}, x509.ExtKeyUsageClientAuth, nil); err != nil {
			return nil, err
		}
	}
	if err := issue("admin", pkix.Name{CommonName: cellAdminUser, Organization: []string{groupCellAdmins}}, x509.ExtKeyUsageClientAuth, nil); err != nil {
		return nil, err
	}
	for _, p := range cellProviders {
		if err := issue(p.cert, pkix.Name{CommonName: p.user, Organization: []string{groupCellProviders}}, x509.ExtKeyUsageClientAuth, nil); err != nil {
			return nil, err
		}
	}
	for h, storage := range hosts {
		if err := issue("hypervisor-"+h, pkix.Name{CommonName: hypervisorPrefix + h, Organization: []string{groupHypervisors}}, x509.ExtKeyUsageClientAuth, storage); err != nil {
			return nil, err
		}
		if err := issue("volumeplugin-"+h, pkix.Name{CommonName: volumePluginPrefix + h, Organization: []string{groupVolumePlugins}}, x509.ExtKeyUsageCodeSigning, nil); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	return n
}

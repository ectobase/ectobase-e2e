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
	"errors"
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
// makes; a cell agent renews its certificate for central itself. A kept environment
// (E2E_KEEP=1, make e2e-up) works that long.
const credentialLifetime = 7 * 24 * time.Hour

// The cell identities (cell-apiserver spec §4.1, cell-controllers spec
// §5.2): user = CN, groups = O. The three controller identities are each
// CN = O (core policy.GroupCellAgent, GroupCellScheduler,
// GroupCellControllerManager); the shared ectobase:cell-controllers of
// before is refused.
const (
	hypervisorPrefix           = "system:hypervisor:"
	groupHypervisors           = "ectobase:hypervisors"
	volumePluginPrefix         = "system:volumeplugin:"
	groupVolumePlugins         = "ectobase:volume-plugins"
	groupCellAgent             = "ectobase:cell-agent"
	groupCellScheduler         = "ectobase:cell-scheduler"
	groupCellControllerManager = "ectobase:cell-controller-manager"
	groupCellProviders         = "ectobase:cell-providers"
	migrationPrefix            = "system:migration:"
	groupMigration             = "ectobase:migration"
	cellAdminUser              = "e2e-cell-admin"
	groupCellAdmins            = "ectobase:cell-admins"
)

// pki is a CA of its own and what it issued, as files: ca.crt, and a <name>.crt and
// <name>.key for each certificate. Keys are PKCS#8.
type pki struct {
	ca    *x509.Certificate
	key   *ecdsa.PrivateKey
	now   time.Time
	files map[string][]byte
}

func newPKI(name string, now time.Time) (*pki, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(credentialLifetime),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &pki{ca: ca, key: key, now: now, files: map[string][]byte{"ca.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}}, nil
}

// issue makes the certificate called name for user cn in group (none if empty),
// with addrs as its IP SANs.
func (p *pki) issue(name, cn, group string, addrs []string, usages ...x509.ExtKeyUsage) error {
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
		Subject:      pkix.Name{CommonName: cn},
		IPAddresses:  sans,
		NotBefore:    p.now.Add(-time.Hour),
		NotAfter:     p.now.Add(credentialLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  usages,
	}
	if group != "" {
		tmpl.Subject.Organization = []string{group}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	p.files[name+".crt"] = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	p.files[name+".key"] = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return nil
}

// CellPKI issues one cell's certificates (cell-apiserver spec §5): a CA of
// its own (ca.crt), the cell-apiserver's serving certificate for ips
// (serving.crt/.key), the three controller processes' (cell-agent.*, scheduler.*,
// controller-manager.*), a cell admin's (admin.*), and three certificates per
// host. hypervisor-<host>.* is the host's own: hosts maps
// each host to its storage addresses, which it names as IP SANs, the only
// addresses the cell lets the host report on its Host (spec §4.2).
// volumeplugin-<host>.* is its volume plugin's, which signs what the host says
// as it lets go of a volume (https://ectobase.dev/operate/certificates/#release-statements): it
// is for code signing alone, and a statement under any other certificate does
// not count. migration-<host>.* is its machine runtime's for live migration, as
// the server and as the client, at the same addresses. A host name must be a
// DNS-1123 label, the validation the cell
// applies to Hosts and hypervisor certificates (validation.IsDNS1123Label,
// which core's runtime.ValidateHostName is).
func CellPKI(hosts map[string][]string, ips []string, now time.Time) (map[string][]byte, error) {
	for _, h := range slices.Sorted(maps.Keys(hosts)) {
		if errs := validation.IsDNS1123Label(h); len(errs) > 0 {
			return nil, fmt.Errorf("host %q: %s", h, strings.Join(errs, "; "))
		}
	}
	p, err := newPKI("ectobase-e2e cell CA", now)
	if err != nil {
		return nil, err
	}
	errs := []error{
		p.issue("serving", "ectobase-cell-apiserver", "", ips, x509.ExtKeyUsageServerAuth),
		p.issue("admin", cellAdminUser, groupCellAdmins, nil, x509.ExtKeyUsageClientAuth),
	}
	for name, group := range map[string]string{"cell-agent": groupCellAgent, "scheduler": groupCellScheduler, "controller-manager": groupCellControllerManager} {
		errs = append(errs, p.issue(name, group, group, nil, x509.ExtKeyUsageClientAuth))
	}
	for h, addrs := range hosts {
		errs = append(errs,
			p.issue("hypervisor-"+h, hypervisorPrefix+h, groupHypervisors, addrs, x509.ExtKeyUsageClientAuth),
			p.issue("volumeplugin-"+h, volumePluginPrefix+h, groupVolumePlugins, nil, x509.ExtKeyUsageCodeSigning),
			p.issue("migration-"+h, migrationPrefix+h, groupMigration, addrs, x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return p.files, nil
}

// ProvidersPKI is the providers' CA (ca.crt), which every cell admits providers
// from and gets through central, and the certificate of each of providers,
// one for all cells, under the name of its Secret.
func ProvidersPKI(providers []cellProvider, now time.Time) (map[string][]byte, error) {
	p, err := newPKI("ectobase-e2e providers CA", now)
	if err != nil {
		return nil, err
	}
	for _, c := range providers {
		if err := p.issue(c.secret, c.user, groupCellProviders, nil, x509.ExtKeyUsageClientAuth); err != nil {
			return nil, err
		}
	}
	return p.files, nil
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	return n
}

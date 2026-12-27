// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// Every certificate of ectobase comes from cert-manager, as in core's guide
// (https://ectobase.dev/operate/): the charts request theirs with certManager.enabled
// (values/), and the harness requests one for the admin of each cell. The kind cluster
// is central's and every cell's Kubernetes, so there is one cert-manager for all.

// CertManagerNamespace is cert-manager's namespace, and CertManagerManifest the flake
// output of its manifest (core's nix/cert-manager.nix).
const (
	CertManagerNamespace = "cert-manager"
	CertManagerManifest  = "cert-manager-manifest"
)

// CertManagerImages are cert-manager's images.
var CertManagerImages = []Image{
	{"image-cert-manager-controller", "", Infra},
	{"image-cert-manager-cainjector", "", Infra},
	{"image-cert-manager-webhook", "", Infra},
}

// certManagerProbe is an Issuer that is only offered to the kube-apiserver, never made.
const certManagerProbe = `{"apiVersion":"cert-manager.io/v1","kind":"Issuer","metadata":{"name":"probe","namespace":"default"},"spec":{"selfSigned":{}}}`

// InstallCertManager installs cert-manager and waits until it takes requests: its
// webhook answers a little after its Deployment is available.
func InstallCertManager(ctx context.Context, e *Env, n *Nix) error {
	if err := loadImages(ctx, n, CertManagerImages, nil); err != nil {
		return err
	}
	manifest, err := n.Path(ctx, CertManagerManifest)
	if err != nil {
		return err
	}
	if _, err := e.Kubectl(ctx, "apply", "--server-side", "-f", manifest); err != nil {
		return err
	}
	if _, err := e.Kubectl(ctx, "-n", CertManagerNamespace, "wait", "--for=condition=Available", "--timeout=5m", "deployment", "--all"); err != nil {
		return err
	}
	return Wait(ctx, 2*time.Minute, time.Second, "cert-manager's webhook", func(ctx context.Context) (bool, error) {
		_, err := e.KubectlStdin(ctx, strings.NewReader(certManagerProbe), "create", "--dry-run=server", "-f", "-")
		return err == nil, err
	})
}

// The certificate of a cell's admin, which the kubeconfig of the cell has
// (https://ectobase.dev/operate/cell/#become-a-cell-admin). Nothing puts a renewed one
// into that kubeconfig, so it is valid for a year, as kubeadm's for central is.
const (
	cellAdminSecret   = "ectobase-cell-admin"
	cellAdminLifetime = 365 * 24 * time.Hour
)

// cellAdminCertificate is the Certificate of cell c's admin.
func cellAdminCertificate(c *Cell) []byte {
	return fmt.Appendf(nil, `apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: %[1]s
  namespace: %[2]s
spec:
  secretName: %[1]s
  commonName: e2e-cell-admin
  subject:
    organizations: ["ectobase:cell-admins"]
  usages: [digital signature, client auth]
  duration: %[3]s
  privateKey: {algorithm: ECDSA, size: 256, rotationPolicy: Always}
  issuerRef: {kind: Issuer, name: ectobase-cell-ca-a}
`, cellAdminSecret, c.Namespace, cellAdminLifetime)
}

// cellCredentials requests the certificate of cell c's admin and waits until
// cert-manager has issued that one and all that core's release of the cell requested.
// Then it writes the kubeconfigs of the admin and of every host into the state
// directory. Those of the hosts are for the tests, and have the certificate of the
// host's computelet.
func cellCredentials(ctx context.Context, e *Env, c *Cell) error {
	if err := e.Apply(ctx, cellAdminCertificate(c)); err != nil {
		return err
	}
	if _, err := e.Kubectl(ctx, "-n", c.Namespace, "wait", "certificate", "--all", "--for=condition=Ready", "--timeout=2m"); err != nil {
		return err
	}
	if err := writeCellKubeconfig(ctx, e, c, e.CellAdminKubeconfig(c), "admin", cellAdminSecret); err != nil {
		return err
	}
	for _, h := range c.Hosts {
		if err := writeCellKubeconfig(ctx, e, c, e.HypervisorKubeconfig(h), "hypervisor-"+h, "ectobase-hypervisor-"+h); err != nil {
			return err
		}
	}
	return nil
}

// writeCellKubeconfig writes the kubeconfig of who, with the certificate in secret of
// cell c's namespace, to path.
func writeCellKubeconfig(ctx context.Context, e *Env, c *Cell, path, who, secret string) error {
	var s struct {
		Data map[string][]byte `json:"data"`
	}
	if err := e.Get(ctx, &s, "-n", c.Namespace, "secret", secret); err != nil {
		return err
	}
	return os.WriteFile(path, CellKubeconfig(c.Name, e.CellServer(c), who, s.Data), 0o600)
}

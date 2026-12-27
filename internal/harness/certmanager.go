// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"strings"
	"time"
)

// Every certificate of ectobase comes from cert-manager, as in core's guide
// (https://ectobase.dev/operate/): the charts request theirs with certManager.enabled
// (values/). The kind cluster
// is central's and every cell's Kubernetes, so there is one cert-manager for all.

// CertManagerNamespace is cert-manager's namespace, and CertManagerManifest the flake
// output of its manifest (nix/cert-manager.nix).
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

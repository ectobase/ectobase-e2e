// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"io"
	"strings"
)

// Kubectl runs kubectl against the cluster: central's kube-apiserver, and
// the pods, Deployments and Secrets of every cell's namespace.
func (e *Env) Kubectl(ctx context.Context, args ...string) (string, error) {
	return Run(ctx, "kubectl", append([]string{"--kubeconfig", e.Kubeconfig()}, args...)...)
}

// KubectlStdin runs kubectl against the cluster with stdin as its input.
func (e *Env) KubectlStdin(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	return Cmd{Name: "kubectl", Args: append([]string{"--kubeconfig", e.Kubeconfig()}, args...), Stdin: stdin}.Run(ctx)
}

// IsNotFound reports whether err is kubectl's answer for a missing object
// or a resource type the cluster does not serve.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	s := Stderr(err)
	return strings.Contains(s, "(NotFound)") || strings.Contains(s, "doesn't have a resource type")
}

// CellKubectl runs kubectl against cell c's cell-apiserver with the
// cell-admin certificate: Hosts, instance and grant copies, cell Leases,
// drain. Pods, Deployments and Helm releases are the cluster's (Kubectl,
// in c.Namespace).
func (e *Env) CellKubectl(ctx context.Context, c *Cell, args ...string) (string, error) {
	return Run(ctx, "kubectl", append([]string{"--kubeconfig", e.CellAdminKubeconfig(c)}, args...)...)
}

// RuntimeKubectl runs kubectl where runtime.ectobase.dev objects are: cell
// c's cell-apiserver (CellKubectl), or central's kube-apiserver when c is
// nil (Kubectl).
func (e *Env) RuntimeKubectl(ctx context.Context, c *Cell, args ...string) (string, error) {
	if c != nil {
		return e.CellKubectl(ctx, c, args...)
	}
	return e.Kubectl(ctx, args...)
}

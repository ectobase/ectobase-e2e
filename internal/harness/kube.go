// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"io"
	"slices"
	"strings"
)

// Kubectl runs kubectl against cluster.
func (e *Env) Kubectl(ctx context.Context, cluster string, args ...string) (string, error) {
	return Run(ctx, "kubectl", append([]string{"--kubeconfig", e.Kubeconfig(cluster)}, args...)...)
}

// KubectlStdin runs kubectl against cluster with stdin as its input.
func (e *Env) KubectlStdin(ctx context.Context, cluster string, stdin io.Reader, args ...string) (string, error) {
	return Cmd{Name: "kubectl", Args: append([]string{"--kubeconfig", e.Kubeconfig(cluster)}, args...), Stdin: stdin}.Run(ctx)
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

// CellKubectl runs kubectl against pool cluster cluster's cell-apiserver
// with the cell-admin certificate: Hosts, instance and grant copies, cell
// Leases, drain. Pods, Deployments and Helm releases are the
// infrastructure's (Kubectl).
func (e *Env) CellKubectl(ctx context.Context, cluster string, args ...string) (string, error) {
	return Run(ctx, "kubectl", append([]string{"--kubeconfig", e.CellAdminKubeconfig(cluster)}, args...)...)
}

// IsPool reports whether cluster is a pool cluster, whose runtime objects
// its cell serves.
func IsPool(cluster string) bool { return slices.Contains(PoolClusters, cluster) }

// RuntimeKubectl runs kubectl where cluster's runtime.ectobase.dev objects
// are: a pool's cell (CellKubectl), central's kube-apiserver (Kubectl).
func (e *Env) RuntimeKubectl(ctx context.Context, cluster string, args ...string) (string, error) {
	if IsPool(cluster) {
		return e.CellKubectl(ctx, cluster, args...)
	}
	return e.Kubectl(ctx, cluster, args...)
}

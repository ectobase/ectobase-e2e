// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"io"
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

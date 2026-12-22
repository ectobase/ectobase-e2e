// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// brokerTokenVolume and brokerTokenFile are where a cell's broker reads its
// token of central (core's chart, templates/broker.yaml): the memory
// emptyDir central-token, mounted at /var/run/ectobase/central, which its
// credential agent writes.
const (
	brokerTokenVolume = "central-token"
	brokerTokenFile   = "token"
)

// tokenReaderLife is how long a token reader (brokerTokenReader) lives:
// long enough to exec into it once.
const tokenReaderLife = 2 * time.Minute

// BrokerToken returns the token cell c's broker authenticates to central
// with now: the principal's token its credential agent last wrote into the
// broker pod's memory volume, not one minted for the test. It is read by
// an ephemeral container of the hostkit image added to the broker's pod
// (brokerTokenReader): it mounts that volume read-only, runs as the pod's
// user and only sleeps, and the token comes back through an exec, so it
// is in no container log. The pod is the cell's broker pod that is Running
// and not being deleted; its name is returned with the token.
func (e *Env) BrokerToken(ctx context.Context, c *Cell) (token, pod string, err error) {
	out, err := e.Kubectl(ctx, "-n", c.Namespace, "get", "pods", "-l", BrokerPods, "-o",
		`jsonpath={range .items[?(@.status.phase=="Running")]}{.metadata.name}{" "}{.metadata.deletionTimestamp}{"\n"}{end}`)
	if err != nil {
		return "", "", err
	}
	if pod = runningPod(out); pod == "" {
		return "", "", fmt.Errorf("%s has no running broker pod: %q", c.Name, out)
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", err
	}
	name := "e2e-token-" + hex.EncodeToString(b[:])
	body, err := brokerTokenReader(name, HostkitRef(e.Tags["e2e"]))
	if err != nil {
		return "", "", err
	}
	if _, err := e.Kubectl(ctx, "-n", c.Namespace, "patch", "pod", pod, "--subresource=ephemeralcontainers", "--type=strategic", "-p", string(body)); err != nil {
		return "", "", err
	}
	if err := Wait(ctx, time.Minute, time.Second, "the token reader "+name+" in "+pod, func(ctx context.Context) (bool, error) {
		out, err := e.Kubectl(ctx, "-n", c.Namespace, "get", "pod", pod, "-o",
			`jsonpath={.status.ephemeralContainerStatuses[?(@.name=="`+name+`")].state.running.startedAt}`)
		return err == nil && strings.TrimSpace(out) != "", err
	}); err != nil {
		return "", "", err
	}
	out, err = e.Kubectl(ctx, "-n", c.Namespace, "exec", pod, "-c", name, "--", "/opt/e2e/bin/cat", "/token/"+brokerTokenFile)
	if err != nil {
		return "", "", err
	}
	token = strings.TrimSpace(out)
	if strings.Count(token, ".") != 2 {
		return "", "", errors.New("the broker's token file holds no JWT")
	}
	return token, pod, nil
}

// runningPod is the first pod of out (lines of a name and its deletion
// timestamp) that is not being deleted, or "".
func runningPod(out string) string {
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if f := strings.Fields(line); len(f) == 1 {
			return f[0]
		}
	}
	return ""
}

// brokerTokenReader is the strategic merge patch of a broker pod's
// ephemeral containers that adds the reader name: image ref (loaded into
// the infra node, never pulled), the broker's token volume read-only at
// /token, and nothing to do but sleep for tokenReaderLife. It inherits the
// pod's security context (a non-root user, the token's owner).
func brokerTokenReader(name, ref string) ([]byte, error) {
	c := map[string]any{
		"name":            name,
		"image":           ref,
		"imagePullPolicy": "Never",
		"command":         []string{"/opt/e2e/bin/sleep", fmt.Sprint(int(tokenReaderLife.Seconds()))},
		"volumeMounts":    []map[string]any{{"name": brokerTokenVolume, "mountPath": "/token", "readOnly": true}},
		"securityContext": map[string]any{
			"allowPrivilegeEscalation": false,
			"readOnlyRootFilesystem":   true,
			"capabilities":             map[string]any{"drop": []string{"ALL"}},
		},
	}
	return json.Marshal(map[string]any{"spec": map[string]any{"ephemeralContainers": []any{c}}})
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestWithoutCredentials(t *testing.T) {
	const key = "AQBx0XtnAAAAABAAq3v2m1ZfJw0o8k9y5LxQ+w=="
	inYAML := base64.StdEncoding.EncodeToString([]byte(key))
	for name, out := range map[string]string{
		"ceph auth ls":     "client.ecto-1.2\n\tkey: " + key + "\n\tcaps: [mon] profile rbd\n",
		"a keyring":        "[client.ectobase]\n\tkey = " + key + "\n",
		"krbd's options":   "10.0.0.2:6789 name=ecto-1.2,key=" + key + " ectobase image -\n",
		"a grant":          "status:\n  authorization:\n    credential: " + inYAML + "\n    generation: 3\n",
		"a grant as JSON":  `{"authorization":{"credential":"` + inYAML + `","generation":3}}`,
		"a key in a log":   "the mapping with " + key + " failed\n",
		"a longer cephx 2": "\tkey: AgAAAGh1dGU" + key + "\n",
	} {
		got := withoutCredentials(out)
		if strings.Contains(got, key) || strings.Contains(got, inYAML) || !strings.Contains(got, "(removed)") {
			t.Errorf("%s: %q", name, got)
		}
	}
	for _, out := range []string{
		"  credentialGeneration: 3\n",
		"  - key: ectobase.dev/host\n    operator: Exists\n",
		"[client.ectobase]\n\tcaps: [mon] profile rbd\n",
	} {
		if got := withoutCredentials(out); got != out {
			t.Errorf("%q became %q", out, got)
		}
	}
}

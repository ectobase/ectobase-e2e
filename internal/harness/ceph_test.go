// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestCephIP(t *testing.T) {
	for subnet, want := range map[string]string{
		"172.18.0.0/16": "172.18.254.211",
		"10.1.2.0/23":   "10.1.2.211",
	} {
		if got, err := CephIP(subnet); err != nil || got != want {
			t.Errorf("CephIP(%s) = %q, %v; want %q", subnet, got, err, want)
		}
	}
	for _, bad := range []string{"10.1.2.0/24", "fc00::/64", "garbage"} {
		if got, err := CephIP(bad); err == nil {
			t.Errorf("CephIP(%s) = %q; want an error", bad, got)
		}
	}
}

func TestContainerExited(t *testing.T) {
	for out, want := range map[string]bool{
		"true 0\n":  false,
		"false 1\n": true,
		"false 0":   true,
	} {
		if got, err := containerExited(out); err != nil || got != want {
			t.Errorf("containerExited(%q) = %v, %v; want %v", out, got, err, want)
		}
	}
	if _, err := containerExited("garbage"); err == nil {
		t.Error("containerExited(garbage) gave no error")
	}
}

// An error about the keyring never shows its content (the key).
func TestKeyringErrorHidesTheKey(t *testing.T) {
	err := checkKeyring("[client.other]\n\tkey = AQBsecretsecret==\n")
	if err == nil || strings.Contains(err.Error(), "AQBsecret") || !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("checkKeyring = %v; want an error with the length, without the key", err)
	}
	if err := checkKeyring("[client.ectobase]\n\tkey = AQB==\n"); err != nil {
		t.Errorf("checkKeyring of the provider's keyring = %v", err)
	}
}

func TestContainerStopped(t *testing.T) {
	if err := containerStopped("true 0\n"); err != nil {
		t.Errorf("a running container: %v", err)
	}
	err := containerStopped("false 2\n")
	var stop stopError
	if err == nil || !errors.As(err, &stop) || !strings.Contains(err.Error(), "false 2") {
		t.Errorf("a stopped container: %v; want a StopWaiting error with its state", err)
	}
	if err := containerStopped("garbage"); err == nil || errors.As(err, &stop) {
		t.Errorf("an unreadable state: %v; want an error that does not stop the wait", err)
	}
}

// The test cluster (Ceph 20) allows aes besides aes256k, so that the
// attachments' users get keys this host's 6.12 kernel maps
// (https://ceph.ectobase.dev/install/ceph/#keys);
// the preferred and service ciphers stay aes256k.
func TestCephAESArgs(t *testing.T) {
	want := [][]string{
		{"mon", "set", "auth_allowed_ciphers", "aes256k,aes"},
		{"config", "set", "mon", "mon_auth_allow_insecure_key", "true"},
	}
	if got := cephAESArgs(); !reflect.DeepEqual(got, want) {
		t.Errorf("cephAESArgs = %v, want %v", got, want)
	}
}

// A container writes why it ended to its standard error.
func TestWithContainerLog(t *testing.T) {
	const key = "AQBx0XtnAAAAABAAq3v2m1ZfJw0o8k9y5LxQ+w=="
	fakeDocker(t, `echo out; echo "ceph-test: not started, key = `+key+`" >&2`)
	ended := errors.New("the container is not running")
	err := withContainerLog(t.Context(), CephContainer, ended)
	if got := err.Error(); !errors.Is(err, ended) || !strings.Contains(got, "out\nceph-test: not started") || strings.Contains(got, key) {
		t.Errorf("withContainerLog = %q", got)
	}
}

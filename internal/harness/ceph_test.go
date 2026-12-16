// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"errors"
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

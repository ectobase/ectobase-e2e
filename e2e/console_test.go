// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const readBootID = "cat /proc/sys/kernel/random/boot_id"

// consoleOfTenant opens vm-a's console as a user of the tenant does: with ectoctl, through
// central and the cell to the host, with the rights get and create on machines/console and
// no other. A command ends with its own status. A second session takes over from the
// first. Without create nobody gets in, whatever they may read.
func consoleOfTenant(t *testing.T) {
	boot := bootID(t, guest(t, vmA))
	user, reader := consoleUser(t, "console-user", "get", "create"), consoleUser(t, "console-reader", "get")
	eventually(t, time.Minute, "the tenant's user to open the console of vm-a", func() (bool, string, error) {
		out, err := onConsole(user, vmA, readBootID)
		return err == nil && strings.TrimSpace(out) == boot, out, err
	})
	if _, err := onConsole(user, vmA, "exit 3"); harness.ExitCode(err) != 3 {
		t.Errorf("a command that exits 3 on vm-a's console: %v; want its status", err)
	}
	if out, err := onConsole(reader, vmA, "true"); harness.ExitCode(err) != harness.ConsoleNotTyped || !strings.Contains(harness.Stderr(err), "machines/console") {
		t.Errorf("without create on machines/console: %q, %v; want 254 and the missing right", out, err)
	}

	first := openConsole(t, user, vmA)
	first.runs(t, "echo first-$((40+2))", "first-42")
	if out, err := onConsole(user, vmA, "echo second"); err != nil || strings.TrimSpace(out) != "second" {
		t.Errorf("a second session on vm-a's console: %q, %v; want it to take over", out, err)
	}
	first.ends(t, 1, "another session has the console now")
}

// consoleUser is the kubeconfig of a user of the tenant's namespace in central, a
// ServiceAccount, that has verbs on machines/console there and no other right.
func consoleUser(t *testing.T, name string, verbs ...string) string {
	t.Helper()
	apply(t, fmt.Sprintf(`apiVersion: v1
kind: ServiceAccount
metadata: {namespace: %[1]s, name: %[2]s}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {namespace: %[1]s, name: %[2]s}
rules:
  - apiGroups: [compute.ectobase.dev]
    resources: [machines/console]
    verbs: [%[3]s]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {namespace: %[1]s, name: %[2]s}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: %[2]s}
subjects:
  - {kind: ServiceAccount, namespace: %[1]s, name: %[2]s}
`, ns, name, strings.Join(verbs, ", ")))
	token := strings.TrimSpace(kubectl(t, "-n", ns, "create", "token", name, "--duration=1h"))
	return centralKubeconfig(t, name, "token: "+token)
}

// onConsole runs command with ectoctl on the console of VM name.
func onConsole(kubeconfig, name, command string) (string, error) {
	return harness.Run(ctx, "ectoctl", "--kubeconfig", kubeconfig, "-n", ns, "console", name, "--", command)
}

// terminal is a call of ectoctl console by somebody at a terminal.
type terminal struct {
	keys *os.File
	done chan struct{} // closed when it ended, with err
	err  error

	mu  sync.Mutex
	out strings.Builder
}

// openConsole opens the console of VM name. The end of the test ends it.
func openConsole(t *testing.T, kubeconfig, name string) *terminal {
	t.Helper()
	keys, tty, err := openTerminal()
	if err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(cctx, "ectoctl", "--kubeconfig", kubeconfig, "-n", ns, "console", name)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Pdeathsig: syscall.SIGKILL}
	err = cmd.Start()
	_ = tty.Close()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	c := &terminal{keys: keys, done: make(chan struct{})}
	go func() {
		// The terminal gives an error once ectoctl has closed it.
		for buf := make([]byte, 4096); ; {
			n, err := keys.Read(buf)
			c.mu.Lock()
			c.out.Write(buf[:n])
			c.mu.Unlock()
			if err != nil {
				break
			}
		}
		c.err = cmd.Wait()
		close(c.done)
	}()
	t.Cleanup(func() {
		cancel()
		<-c.done
		_ = keys.Close()
		if t.Failed() {
			t.Logf("the console of %s showed:\n%s", name, c.shown())
		}
	})
	return c
}

// openTerminal is a new terminal: the side of the person, and that of the program.
func openTerminal() (keys, tty *os.File, err error) {
	keys, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	n, err := unix.IoctlGetInt(int(keys.Fd()), unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(int(keys.Fd()), unix.TIOCSPTLCK, 0)
	}
	if err == nil {
		tty, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	}
	if err != nil {
		_ = keys.Close()
		return nil, nil, fmt.Errorf("a terminal: %w", err)
	}
	return keys, tty, nil
}

func (c *terminal) shown() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.String()
}

func (c *terminal) sees(t *testing.T, text string) {
	t.Helper()
	eventually(t, 2*time.Minute, "the console to show "+text, func() (bool, string, error) {
		return strings.Contains(c.shown(), text), "", nil
	})
}

// runs types line until want comes: what is typed without a session is lost. The line has
// to show something else than want while it is typed.
func (c *terminal) runs(t *testing.T, line, want string) {
	t.Helper()
	eventually(t, 2*time.Minute, "the console to answer "+line, func() (bool, string, error) {
		if !strings.Contains(c.shown(), want) {
			if _, err := c.keys.WriteString(line + "\n"); err != nil {
				return false, "", err
			}
			time.Sleep(time.Second)
		}
		return strings.Contains(c.shown(), want), "", nil
	})
}

// ends waits until ectoctl has ended, and fails unless it did so with status and text.
func (c *terminal) ends(t *testing.T, status int, text string) {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(time.Minute):
		t.Fatalf("the console is still open; want its end with %q", text)
	}
	got := 0
	if c.err != nil {
		got = harness.ExitCode(c.err)
	}
	if got != status || !strings.Contains(c.shown(), text) {
		t.Errorf("the console ended with %d (%v), want %d and %q", got, c.err, status, text)
	}
}

// leave types ctrl-].
func (c *terminal) leave(t *testing.T) {
	t.Helper()
	if _, err := c.keys.WriteString("\x1d"); err != nil {
		t.Fatal(err)
	}
	c.ends(t, 0, "left the console")
}

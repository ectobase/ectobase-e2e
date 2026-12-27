// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const (
	// moveTimeout is how long demo move waits for the VM at its new place.
	moveTimeout = 10 * time.Minute
	// settle is how long a refusal of the Machine's Migration condition may be that of an
	// earlier request.
	settle = 15 * time.Second
	// The annotations that ask central for a move.
	annMigrate = "compute.ectobase.dev/migrate"
	annMode    = "compute.ectobase.dev/migrate-mode"
)

// move moves the Machine c.name to the cell c.to, as an operator does it by hand
// (https://ectobase.dev/operate/machines/#a-planned-move): its cellSelector is narrowed to that cell, the move is asked for, and once the
// VM is there it gets its old selector back. If the VM is in that cell already, it goes to
// another host there. A move that does not happen is taken back.
func move(ctx context.Context, e *harness.Env, c call) (err error) {
	m, err := e.Machine(ctx, harness.TenantNamespace, c.name)
	if err != nil {
		return err
	}
	from := m.Status
	if from.Epoch == 0 || from.Host == "" {
		return fmt.Errorf("%s runs nowhere yet: %s", c.name, placement(m))
	}
	mode := "Offline"
	if c.live {
		mode = "Live"
	}
	asked := false
	defer func() {
		// Also after a ^C.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err != nil && asked {
			err = errors.Join(err, kubectl(ctx, e, "annotate", "machine", c.name, annMigrate+"-", annMode+"-"))
		}
		err = errors.Join(err, kubectl(ctx, e, "patch", "machine", c.name, "--type=merge", "-p", selectorPatch(m.Spec.CellSelector)))
	}()
	only := map[string]any{"matchLabels": map[string]any{harness.CellNameLabel: c.to.Name}}
	if err := kubectl(ctx, e, "patch", "machine", c.name, "--type=merge", "-p", selectorPatch(only)); err != nil {
		return err
	}
	asked = true
	start := time.Now()
	if err := kubectl(ctx, e, "annotate", "machine", c.name, "--overwrite", fmt.Sprintf("%s=%d", annMigrate, from.Epoch), annMode+"="+mode); err != nil {
		return err
	}
	return harness.Wait(ctx, moveTimeout, time.Second, c.name+" to move", func(ctx context.Context) (bool, error) {
		m, err := e.Machine(ctx, harness.TenantNamespace, c.name)
		if err != nil {
			return false, err
		}
		done, refused := moved(m, from.Epoch)
		switch {
		case done:
			fmt.Printf("%s moved from %s (%s) to %s (%s) in %.0f s, epoch %d to %d\n", c.name,
				from.Host, harness.CellOf(from.Host), m.Status.Host, harness.CellOf(m.Status.Host),
				time.Since(start).Seconds(), from.Epoch, m.Status.Epoch)
			return true, nil
		case refused != "" && time.Since(start) > settle:
			return false, harness.StopWaiting(fmt.Errorf("%s did not move: %s", c.name, refused))
		}
		return false, errors.New(placement(m))
	})
}

// moved reports whether m left its assignment of epoch from and is at its new place, or why
// the request was refused or given up.
func moved(m harness.Machine, from int64) (done bool, refused string) {
	c := harness.ConditionOf(m.Status.Conditions, "Migration")
	if c == nil || m.Status.Migration != nil && m.Status.Migration.Phase != "" {
		return false, ""
	}
	if m.Status.Epoch == from {
		if c.Reason == "Blocked" || c.Reason == "RolledBack" {
			return false, c.Reason + ": " + c.Message
		}
		return false, ""
	}
	up := m.Status.State == "Running" || m.Spec.Power == "Off"
	return up && m.Status.Host != "" && c.Status == "True" && c.Reason == "Succeeded", ""
}

// placement is what m's status says of its place and its move.
func placement(m harness.Machine) string {
	s := fmt.Sprintf("state %q, host %q, epoch %d", m.Status.State, m.Status.Host, m.Status.Epoch)
	for _, c := range m.Status.Conditions {
		if c.Type == "Migration" || c.Type == "Scheduled" && c.Status != "True" {
			s += fmt.Sprintf(", %s=%s/%s %s", c.Type, c.Status, c.Reason, c.Message)
		}
	}
	return s
}

// selectorPatch is the merge patch that sets a Machine's cellSelector, or removes it.
func selectorPatch(selector map[string]any) string {
	var v any
	if selector != nil {
		v = selector
	}
	b, _ := json.Marshal(map[string]any{"spec": map[string]any{"cellSelector": v}}) // from JSON: cannot fail
	return string(b)
}

// kubectl prints and runs a command that changes something in central's namespace of the
// demo.
func kubectl(ctx context.Context, e *harness.Env, args ...string) error {
	fmt.Println("+ kubectl " + quote(args))
	_, err := e.Kubectl(ctx, append([]string{"-n", harness.TenantNamespace}, args...)...)
	return err
}

// quote writes args as a shell takes them.
func quote(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if out[i] = a; strings.ContainsAny(a, " {}\"$*") {
			out[i] = "'" + a + "'"
		}
	}
	return strings.Join(out, " ")
}

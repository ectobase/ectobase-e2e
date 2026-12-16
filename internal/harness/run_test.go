// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRunReturnsStdout(t *testing.T) {
	out, err := Run(t.Context(), "sh", "-c", "echo out; echo err >&2")
	if err != nil || out != "out\n" {
		t.Fatalf("Run = %q, %v; want %q, nil", out, err, "out\n")
	}
}

func TestRunFailureCarriesStderrAndStatus(t *testing.T) {
	out, err := Run(t.Context(), "sh", "-c", "echo partial; echo boom >&2; exit 3")
	if err == nil {
		t.Fatal("a failing command returned no error")
	}
	if out != "partial\n" {
		t.Errorf("stdout = %q, want %q", out, "partial\n")
	}
	if !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "sh -c") {
		t.Errorf("error %q names neither the command nor its stderr", err)
	}
	if got := ExitCode(err); got != 3 {
		t.Errorf("ExitCode = %d, want 3", got)
	}
	if got := Stderr(err); got != "boom" {
		t.Errorf("Stderr = %q, want boom", got)
	}
}

func TestCmdDirStdinEnv(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out, err := Cmd{
		Name:  "sh",
		Args:  []string{"-c", `pwd; cat; echo "$E2E_X"`},
		Dir:   dir,
		Stdin: strings.NewReader("in\n"),
		Env:   []string{"E2E_X=x"},
	}.Run(t.Context())
	if want := dir + "\nin\nx\n"; err != nil || out != want {
		t.Fatalf("Run = %q, %v; want %q", out, err, want)
	}
}

func TestExitCodeOfANonExitError(t *testing.T) {
	_, err := Run(t.Context(), "/nonexistent/e2e-binary")
	if err == nil || ExitCode(err) != -1 {
		t.Fatalf("Run of a missing binary = %v, ExitCode %d; want an error and -1", err, ExitCode(err))
	}
}

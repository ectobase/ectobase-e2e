// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ectobase/ectobase-e2e/internal/kubeconfig"
)

// DemoContext is central's context in the user's kubeconfig (AddContexts). Those of the cells
// have the cell's name behind it.
const DemoContext = "ectobase-demo"

// contextsFile records what AddContexts did, for RemoveContexts.
const contextsFile = "contexts.json"

type contextsRecord struct {
	Files  []string `json:"files"`  // the kubeconfigs that kubectl read then
	Before string   `json:"before"` // the current context until then
}

func contextNames() (names []string) {
	names = append(names, DemoContext)
	for _, c := range Cells {
		names = append(names, DemoContext+"-"+c.Name)
	}
	return names
}

// DemoContexts are the contexts of central and of each cell, with their administrators and the
// namespace of the tenant.
func (e *Env) DemoContexts() ([]kubeconfig.Context, error) {
	sources := []string{e.Kubeconfig()}
	for _, c := range Cells {
		sources = append(sources, e.CellAdminKubeconfig(c))
	}
	contexts := make([]kubeconfig.Context, len(sources))
	for i, name := range contextNames() {
		var err error
		if contexts[i], err = kubeconfig.Read(sources[i], name, TenantNamespace); err != nil {
			return nil, err
		}
	}
	return contexts, nil
}

// AddContexts adds the contexts of central and of the cells to the first of files that is
// there, as kind does, and makes central's the current one. It returns the file.
func (e *Env) AddContexts(files []string) (string, error) {
	// Once more: what was the current context before the first time is still what comes back.
	if err := RemoveContexts(e.Repo); err != nil {
		return "", err
	}
	files = append([]string{}, files...)
	for i := range files {
		// make demo-down may run in another directory.
		var err error
		if files[i], err = filepath.Abs(files[i]); err != nil {
			return "", err
		}
	}
	contexts, err := e.DemoContexts()
	if err != nil {
		return "", err
	}
	// The record comes first: what is removed without having been added does no harm.
	before, err := kubeconfig.Current(files)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(contextsRecord{Files: files, Before: before})
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(e.Path(contextsFile), b, 0o600); err != nil {
		return "", err
	}
	return kubeconfig.Add(files, contexts)
}

// RemoveContexts removes the contexts that AddContexts added for the environment of repo, and
// makes the earlier one the current one again if it is still there. Without AddContexts it
// does nothing.
func RemoveContexts(repo string) error {
	file := filepath.Join(StateDir(repo), contextsFile)
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	r := contextsRecord{}
	if err := json.Unmarshal(b, &r); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if err := kubeconfig.Remove(r.Files, contextNames(), r.Before); err != nil {
		return err
	}
	return os.Remove(file)
}

// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package kubeconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// lockTimeout is how long to wait for another.
var lockTimeout = 10 * time.Second

// lock takes the lock of file as client-go does: a file beside it that only one can create.
// It waits for another, and never takes one away, as nothing says whose it is.
func lock(file string) (unlock func(), err error) {
	name := file + ".lock"
	for end := time.Now().Add(lockTimeout); ; time.Sleep(50 * time.Millisecond) {
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL, 0)
		if err == nil {
			return func() { _ = os.Remove(name) }, f.Close()
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if time.Now().After(end) {
			return nil, fmt.Errorf("somebody else changes %s. If no kubectl or kind runs, remove %s", file, name)
		}
	}
}

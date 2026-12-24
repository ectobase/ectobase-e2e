// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Command e2e-bench-report prints the statistics of a live migration
// benchmark's results, and with a baseline how they compare with it:
//
//	e2e-bench-report DIR [BASELINE-DIR]
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/ectobase/ectobase-e2e/internal/bench"
)

func main() {
	if err := report(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "e2e-bench-report:", err)
		os.Exit(1)
	}
}

func report(args []string) error {
	if len(args) != 1 && len(args) != 2 {
		return fmt.Errorf("want DIR [BASELINE-DIR], got %q", args)
	}
	var sets [][]bench.Run
	for _, dir := range args {
		runs, err := bench.Load(filepath.Join(dir, bench.RunsFile))
		if err != nil {
			return err
		}
		sets = append(sets, runs)
	}
	bench.Report(os.Stdout, sets[0])
	if len(sets) == 2 {
		bench.Compare(os.Stdout, sets[1], sets[0])
	}
	return nil
}

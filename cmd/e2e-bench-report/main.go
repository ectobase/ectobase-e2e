// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Command e2e-bench-report prints the statistics of a live migration
// benchmark's results, and with a baseline how they compare with it:
//
//	e2e-bench-report DIR[,DIR...] [BASELINE-DIR[,DIR...]]
//
// Several directories are taken together, one environment's results each.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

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
		return fmt.Errorf("want DIR[,DIR...] [BASELINE-DIR[,DIR...]], got %q", args)
	}
	var sets [][]bench.Run
	for _, dirs := range args {
		var set []bench.Run
		for _, dir := range strings.Split(dirs, ",") {
			runs, err := bench.Load(filepath.Join(dir, bench.RunsFile))
			if err != nil {
				return err
			}
			for i := range runs {
				runs[i].Environment = filepath.Base(dir)
			}
			set = append(set, runs...)
		}
		sets = append(sets, set)
	}
	bench.Report(os.Stdout, sets[0])
	if len(sets) == 2 {
		bench.Compare(os.Stdout, sets[1], sets[0])
		bench.Environments(os.Stdout, slices.Concat(sets[1], sets[0]))
	}
	return nil
}

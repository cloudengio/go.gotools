// Copyright 2026 cloudeng llc. All rights reserved.
// Use of this source code is governed by the Apache-2.0
// license that can be found in the LICENSE file.

// gomodtidy scans a repository for multiple and nested go.mod files, builds
// a dependency graph from local replace directives within the repository, and
// runs 'go mod tidy' in topological order for any module that needs it.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"cloudeng.io/cmdutil/flags"
)

type cliFlags struct {
	DryRun  bool `flag:"dry-run,false,report which modules would be tidied without modifying any files"`
	Force   bool `flag:"force,false,run go mod tidy even if go mod tidy -diff reports no changes"`
	Verbose bool `flag:"verbose,false,print detailed progress and diffs"`
}

var cmdFlags cliFlags

func main() {
	if err := flags.RegisterFlagsInStruct(flag.CommandLine, "flag", &cmdFlags, nil, nil); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	flag.Parse()

	root := "."
	if args := flag.Args(); len(args) > 0 {
		if len(args) > 1 {
			fmt.Fprintf(os.Stderr, "usage: gomodtidy [flags] [dir]\n")
			os.Exit(2)
		}
		root = args[0]
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := tidyRepo(ctx, root, options(cmdFlags), os.Stdout, execRunner{})
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

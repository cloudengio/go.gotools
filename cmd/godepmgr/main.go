// Copyright 2026 cloudeng llc. All rights reserved.
// Use of this source code is governed by the Apache-2.0
// license that can be found in the LICENSE file.

// godepmgr manages dependencies across multi-module Go repositories.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"syscall"

	"cloudeng.io/cmdutil"
	"cloudeng.io/cmdutil/flags"
	"cloudeng.io/cmdutil/subcmd"
)

const cmdSpec = `name: godepmgr
summary: manage dependencies across multi-module Go repositories
commands:
  - name: modreplace
    summary: add local replace directives for transitive workspace dependencies
    args:
      - "[<dir>] - module directory (defaults to .)"
  - name: modtidy
    summary: run go mod tidy in dependency order across local replace directives
    args:
      - "[<dir>] - repository root directory (defaults to .)"
  - name: update-latest
    summary: update external go.work dependencies to their latest GitHub commit
    args:
      - "[<dir>] - repository root directory (defaults to .)"
`

// GlobalFlags are the flags common to all godepmgr subcommands.
type GlobalFlags struct {
	DryRun           bool `subcmd:"dry-run,false,'report what would be done without modifying any files; each module is checked against its dependencies as they are now, so modules that would only need tidying after a dependency is tidied are not reported'"`
	Force            bool `subcmd:"force,false,perform updates even if modules appear up to date"`
	Verbose          bool `subcmd:"verbose,false,print detailed progress and diffs"`
	CwdToGitToplevel bool `subcmd:"cwd-to-git-toplevel,true,run from the git repository top-level directory"`
}

// ModReplaceFlags are the flags for the modreplace subcommand.
type ModReplaceFlags struct {
	Prefix string `subcmd:"prefix,,import path prefix to match (required)"`
	Pkg    string `subcmd:"pkg,./...,package path passed to go list"`
	GoWork string `subcmd:"gowork,,path to go.work file (defaults to go env GOWORK or <dir>/go.work)"`
}

// ModTidyFlags are the flags for the modtidy subcommand.
type ModTidyFlags struct {
	ModTidy flags.Enum[tidyMode] `subcmd:"mod-tidy,modreplace,'when to run go mod tidy: always, never, or modreplace'"`
}

// UpdateLatestFlags are the flags for the update-latest subcommand.
type UpdateLatestFlags struct {
	GoWork  string               `subcmd:"gowork,,path to go.work file (defaults to go env GOWORK or <dir>/go.work)"`
	Branch  string               `subcmd:"branch,HEAD,remote git ref on origin to resolve (e.g. HEAD or refs/heads/main)"`
	ModTidy flags.Enum[tidyMode] `subcmd:"mod-tidy,never,'which other modules to tidy after updating: always, never, or modreplace; modules that go get ran in are always tidied'"`
}

func createCLI(gf *GlobalFlags) *subcmd.CommandSetYAML {
	cmdSet := subcmd.MustFromYAML(cmdSpec)
	cmdSet.Set("modreplace").MustRunner(func(ctx context.Context, values any, args []string) error {
		return modReplaceCmd(ctx, gf, values, args)
	}, &ModReplaceFlags{})
	cmdSet.Set("modtidy").MustRunner(func(ctx context.Context, values any, args []string) error {
		return modTidyCmd(ctx, gf, values, args)
	}, &ModTidyFlags{})
	cmdSet.Set("update-latest").MustRunner(func(ctx context.Context, values any, args []string) error {
		return updateLatestCmd(ctx, gf, values, args)
	}, &UpdateLatestFlags{})
	return cmdSet
}

func targetDir(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return "."
}

func (gf *GlobalFlags) options() options {
	return options{
		DryRun:           gf.DryRun,
		Force:            gf.Force,
		Verbose:          gf.Verbose,
		CwdToGitToplevel: gf.CwdToGitToplevel,
	}
}

func modReplaceCmd(ctx context.Context, gf *GlobalFlags, values any, args []string) error {
	rf := values.(*ModReplaceFlags)
	opts := modReplaceOptions{
		options: gf.options(),
		Prefix:  rf.Prefix,
		Pkg:     rf.Pkg,
		GoWork:  rf.GoWork,
	}
	return modReplaceRepo(ctx, targetDir(args), opts, os.Stdout, execRunner{})
}

func modTidyCmd(ctx context.Context, gf *GlobalFlags, values any, args []string) error {
	mf := values.(*ModTidyFlags)
	opts := gf.options()
	opts.ModTidy = mf.ModTidy.Value
	return tidyRepo(ctx, targetDir(args), opts, os.Stdout, execRunner{})
}

func updateLatestCmd(ctx context.Context, gf *GlobalFlags, values any, args []string) error {
	uf := values.(*UpdateLatestFlags)
	opts := updateOptions{
		options: gf.options(),
		GoWork:  uf.GoWork,
		Branch:  uf.Branch,
	}
	opts.ModTidy = uf.ModTidy.Value
	return updateLatestRepo(ctx, targetDir(args), opts, os.Stdout, execRunner{})
}

func main() {
	ctx, cancel := context.WithCancelCause(context.Background())
	var gf GlobalFlags
	cli := createCLI(&gf)
	fs := subcmd.NewFlagSet().MustRegisterFlagStruct(&gf, nil, nil)
	cli.WithGlobalFlags(fs)

	cmdutil.HandleSignals(func() { cancel(cmdutil.ErrInterrupt) }, os.Interrupt, syscall.SIGTERM)
	if err := cli.Dispatch(ctx); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		if errors.Is(err, cmdutil.ErrInterrupt) || errors.Is(err, context.Canceled) {
			os.Exit(130) // the conventional status for a run stopped by SIGINT
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

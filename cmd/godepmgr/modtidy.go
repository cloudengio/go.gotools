// Copyright 2026 cloudeng llc. All rights reserved.
// Use of this source code is governed by the Apache-2.0
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"cloudeng.io/go/internal/gowork"
	"golang.org/x/mod/modfile"
)

type tidyMode string

const (
	tidyAlways     tidyMode = "always"
	tidyNever      tidyMode = "never"
	tidyModReplace tidyMode = "modreplace"
)

func (tidyMode) EnumValues() map[string]tidyMode {
	return map[string]tidyMode{
		"always":     tidyAlways,
		"never":      tidyNever,
		"modreplace": tidyModReplace,
	}
}

type options struct {
	DryRun           bool
	Force            bool
	Verbose          bool
	CwdToGitToplevel bool
	ModTidy          tidyMode
	// MustTidy holds the directories of modules to tidy whatever ModTidy is,
	// such as those that update-latest ran go get in.
	MustTidy map[string]bool
}

// moduleEnv is the environment for commands that change a module's go.mod or
// go.sum: outside of workspace mode, so that checksums are written to the
// module's own go.sum rather than to go.work.sum.
var moduleEnv = []string{"GOWORK=off"}

type cmdRunner interface {
	// Run runs name in dir with env added to the environment.
	Run(ctx context.Context, dir string, env []string, name string, args ...string) (stdout, stderr []byte, err error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

type moduleInfo struct {
	Path  string
	Dir   string
	GoMod string
	File  *modfile.File
}

// cmdError wraps err from running what in dir with the command's stderr.
func cmdError(what, dir string, err error, stderr []byte) error {
	if msg := strings.TrimSpace(string(stderr)); msg != "" {
		return fmt.Errorf("%s in %s: %w: %s", what, dir, err, msg)
	}
	return fmt.Errorf("%s in %s: %w", what, dir, err)
}

type moduleGraph struct {
	sccs [][]*moduleInfo
	deps map[string][]*moduleInfo
	// inReplace holds the modules that have a directory replace directive or
	// are the target of one from another module in the repository.
	inReplace map[string]bool
}

func resolveRepoRoot(ctx context.Context, root string, toTopLevel bool, runner cmdRunner) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve root %q: %w", root, err)
	}
	if !toTopLevel {
		return absRoot, nil
	}
	stdout, _, err := runner.Run(ctx, absRoot, nil, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return absRoot, nil
	}
	if top := strings.TrimSpace(string(stdout)); top != "" {
		return top, nil
	}
	return absRoot, nil
}

func tidyRepo(ctx context.Context, root string, opts options, out io.Writer, runner cmdRunner) error {
	mode := opts.ModTidy
	if mode == "" {
		mode = tidyModReplace
	}
	if mode == tidyNever && len(opts.MustTidy) == 0 {
		return nil
	}
	absRoot, err := resolveRepoRoot(ctx, root, opts.CwdToGitToplevel, runner)
	if err != nil {
		return err
	}
	modules, err := discoverModules(absRoot)
	if err != nil {
		return err
	}
	if len(modules) == 0 {
		if opts.Verbose {
			fmt.Fprintf(out, "no go.mod files found under %s\n", absRoot)
		}
		return nil
	}
	graph, err := buildGraph(absRoot, modules)
	if err != nil {
		return err
	}
	return processModules(ctx, absRoot, graph, mode, opts, out, runner)
}

func processModules(ctx context.Context, absRoot string, graph *moduleGraph, mode tidyMode, opts options, out io.Writer, runner cmdRunner) error {
	tidied := make(map[string]bool, len(graph.deps))
	for _, scc := range graph.sccs {
		if !sccSelected(scc, graph, mode, opts.MustTidy) {
			if opts.Verbose {
				for _, m := range scc {
					fmt.Fprintf(out, "skip (no replace): %s (%s)\n", displayDir(absRoot, m.Dir), m.Path)
				}
			}
			continue
		}
		if len(scc) == 1 {
			if err := processSingleModule(ctx, absRoot, scc[0], graph.deps[scc[0].Dir], tidied, opts, out, runner); err != nil {
				return err
			}
			continue
		}
		if err := processCyclicSCC(ctx, absRoot, scc, graph.deps, tidied, opts, out, runner); err != nil {
			return err
		}
	}
	return nil
}

// sccSelected reports whether the modules in scc are to be considered for
// tidying under mode, or because one of them must be tidied.
func sccSelected(scc []*moduleInfo, graph *moduleGraph, mode tidyMode, mustTidy map[string]bool) bool {
	for _, m := range scc {
		if mustTidy[m.Dir] {
			return true
		}
	}
	switch mode {
	case tidyAlways:
		return true
	case tidyModReplace:
		return len(scc) > 1 || graph.inReplace[scc[0].Dir]
	}
	return false
}

// mustCheck reports whether m is to be tidied without asking go mod tidy -diff:
// with --force, or in a dry run for a module whose go.mod a real run would
// have changed first.
func mustCheck(m *moduleInfo, opts options) bool {
	return opts.Force || (opts.DryRun && opts.MustTidy[m.Dir])
}

func processSingleModule(ctx context.Context, absRoot string, m *moduleInfo, deps []*moduleInfo, tidied map[string]bool, opts options, out io.Writer, runner cmdRunner) error {
	relDir := displayDir(absRoot, m.Dir)
	depTidied := hasTidiedDep(deps, tidied)
	needs, diff, err := checkNeedsTidy(ctx, runner, m.Dir, mustCheck(m, opts))
	if err != nil {
		return err
	}
	if !needs {
		if opts.Verbose {
			fmt.Fprintf(out, "ok: %s (%s)\n", relDir, m.Path)
		}
		return nil
	}
	if err := applyTidy(ctx, runner, m, relDir, depTidied, diff, opts, out); err != nil {
		return err
	}
	tidied[m.Dir] = true
	return nil
}

func processCyclicSCC(ctx context.Context, absRoot string, scc []*moduleInfo, deps map[string][]*moduleInfo, tidied map[string]bool, opts options, out io.Writer, runner cmdRunner) error {
	maxPasses := len(scc) + 2
	if opts.DryRun {
		maxPasses = 1
	}
	for pass := range maxPasses {
		changed := false
		for _, m := range scc {
			relDir := displayDir(absRoot, m.Dir)
			depTidied := hasTidiedDep(deps[m.Dir], tidied)
			force := mustCheck(m, opts) && pass == 0
			needs, diff, err := checkNeedsTidy(ctx, runner, m.Dir, force)
			if err != nil {
				return err
			}
			if !needs {
				if opts.Verbose && pass == 0 {
					fmt.Fprintf(out, "ok: %s (%s)\n", relDir, m.Path)
				}
				continue
			}
			if err := applyTidy(ctx, runner, m, relDir, depTidied, diff, opts, out); err != nil {
				return err
			}
			tidied[m.Dir] = true
			changed = true
		}
		if !changed {
			return nil
		}
	}
	if opts.DryRun {
		return nil
	}
	names := make([]string, len(scc))
	for i, m := range scc {
		names[i] = m.Path
	}
	return fmt.Errorf("replace cycle (%s) did not converge after %d passes", strings.Join(names, ", "), maxPasses)
}

func hasTidiedDep(deps []*moduleInfo, tidied map[string]bool) bool {
	for _, d := range deps {
		if tidied[d.Dir] {
			return true
		}
	}
	return false
}

func checkNeedsTidy(ctx context.Context, runner cmdRunner, dir string, force bool) (bool, string, error) {
	if force {
		return true, "", nil
	}
	stdout, stderr, err := runner.Run(ctx, dir, moduleEnv, "go", "mod", "tidy", "-diff")
	if err == nil {
		return false, "", nil
	}
	if len(bytes.TrimSpace(stdout)) > 0 {
		return true, string(stdout), nil
	}
	return false, "", cmdError("go mod tidy -diff", dir, err, stderr)
}

func applyTidy(ctx context.Context, runner cmdRunner, m *moduleInfo, relDir string, depTidied bool, diff string, opts options, out io.Writer) error {
	reason := ""
	if depTidied {
		reason = " [dependency updated]"
	}
	if opts.DryRun {
		fmt.Fprintf(out, "would run: go mod tidy in %s (%s)%s\n", relDir, m.Path, reason)
		if opts.Verbose && diff != "" {
			fmt.Fprint(out, diff)
		}
		return nil
	}
	fmt.Fprintf(out, "tidying %s (%s)%s\n", relDir, m.Path, reason)
	if opts.Verbose && diff != "" {
		fmt.Fprint(out, diff)
	}
	if _, stderr, err := runner.Run(ctx, m.Dir, moduleEnv, "go", "mod", "tidy"); err != nil {
		return cmdError("go mod tidy", m.Dir, err, stderr)
	}
	return nil
}

func discoverModules(absRoot string) ([]*moduleInfo, error) {
	var modules []*moduleInfo
	err := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != absRoot && shouldSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "go.mod" {
			return nil
		}
		mod, err := parseModule(path)
		if err != nil {
			return err
		}
		modules = append(modules, mod)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(modules, func(a, b *moduleInfo) int {
		return strings.Compare(a.Dir, b.Dir)
	})
	return modules, nil
}

func shouldSkipDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "vendor", "node_modules", "testdata":
		return true
	}
	return false
}

func parseModule(goModPath string) (*moduleInfo, error) {
	data, err := os.ReadFile(goModPath) //nolint:gosec // goModPath is discovered within the target repo
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", goModPath, err)
	}
	f, err := modfile.Parse(goModPath, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", goModPath, err)
	}
	if f.Module == nil {
		return nil, fmt.Errorf("no module directive in %s", goModPath)
	}
	return &moduleInfo{
		Path:  f.Module.Mod.Path,
		Dir:   filepath.Dir(goModPath),
		GoMod: goModPath,
		File:  f,
	}, nil
}

func buildGraph(absRoot string, modules []*moduleInfo) (*moduleGraph, error) {
	byDir := make(map[string]*moduleInfo, len(modules))
	for _, m := range modules {
		byDir[m.Dir] = m
	}

	deps := make(map[string][]*moduleInfo, len(modules))
	inReplace := make(map[string]bool, len(modules))
	for _, m := range modules {
		seen := map[string]bool{}
		for _, rep := range m.File.Replace {
			if rep.New.Version != "" {
				continue // a version replace does not tie m to local code
			}
			inReplace[m.Dir] = true
			targetDir := rep.New.Path
			if !filepath.IsAbs(targetDir) {
				targetDir = filepath.Join(m.Dir, targetDir)
			}
			targetDir = filepath.Clean(targetDir)
			if !gowork.IsSubdir(absRoot, targetDir) {
				continue
			}
			dep, ok := byDir[targetDir]
			if !ok || dep.Dir == m.Dir || seen[dep.Dir] {
				continue
			}
			seen[dep.Dir] = true
			inReplace[dep.Dir] = true
			deps[m.Dir] = append(deps[m.Dir], dep)
		}
		slices.SortFunc(deps[m.Dir], func(a, b *moduleInfo) int {
			return strings.Compare(a.Dir, b.Dir)
		})
	}

	sccs := tarjanSCC(modules, deps)
	return &moduleGraph{sccs: sccs, deps: deps, inReplace: inReplace}, nil
}

type sccFinder struct {
	deps    map[string][]*moduleInfo
	index   int
	indices map[string]int
	lowlink map[string]int
	onStack map[string]bool
	stack   []*moduleInfo
	sccs    [][]*moduleInfo
}

func tarjanSCC(modules []*moduleInfo, deps map[string][]*moduleInfo) [][]*moduleInfo {
	f := &sccFinder{
		deps:    deps,
		indices: make(map[string]int, len(modules)),
		lowlink: make(map[string]int, len(modules)),
		onStack: make(map[string]bool, len(modules)),
	}
	for _, m := range modules {
		if f.indices[m.Dir] == 0 {
			f.strongConnect(m)
		}
	}
	return f.sccs
}

func (f *sccFinder) strongConnect(m *moduleInfo) {
	f.index++
	f.indices[m.Dir] = f.index
	f.lowlink[m.Dir] = f.index
	f.stack = append(f.stack, m)
	f.onStack[m.Dir] = true

	for _, dep := range f.deps[m.Dir] {
		if f.indices[dep.Dir] == 0 {
			f.strongConnect(dep)
			if f.lowlink[dep.Dir] < f.lowlink[m.Dir] {
				f.lowlink[m.Dir] = f.lowlink[dep.Dir]
			}
		} else if f.onStack[dep.Dir] && f.indices[dep.Dir] < f.lowlink[m.Dir] {
			f.lowlink[m.Dir] = f.indices[dep.Dir]
		}
	}

	if f.lowlink[m.Dir] != f.indices[m.Dir] {
		return
	}
	var scc []*moduleInfo
	for {
		w := f.stack[len(f.stack)-1]
		f.stack = f.stack[:len(f.stack)-1]
		f.onStack[w.Dir] = false
		scc = append(scc, w)
		if w.Dir == m.Dir {
			break
		}
	}
	slices.SortFunc(scc, func(a, b *moduleInfo) int {
		return strings.Compare(a.Dir, b.Dir)
	})
	f.sccs = append(f.sccs, scc)
}

func displayDir(absRoot, dir string) string {
	rel, err := filepath.Rel(absRoot, dir)
	if err != nil || rel == "." {
		return "."
	}
	return rel
}

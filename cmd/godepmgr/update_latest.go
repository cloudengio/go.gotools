// Copyright 2026 cloudeng llc. All rights reserved.
// Use of this source code is governed by the Apache-2.0
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"cloudeng.io/go/internal/gowork"
)

type updateOptions struct {
	options
	GoWork string
	Branch string
}

type externalModule struct {
	Path string
	Dir  string
}

func updateLatestRepo(ctx context.Context, root string, opts updateOptions, out io.Writer, runner cmdRunner) error {
	absRoot, err := resolveRepoRoot(ctx, root, opts.CwdToGitToplevel, runner)
	if err != nil {
		return err
	}
	ref := opts.Branch
	if ref == "" {
		ref = "HEAD"
	}

	workFile, err := locateGoWork(ctx, absRoot, opts.GoWork, runner)
	if err != nil {
		return err
	}
	external, err := externalWorkspaceModules(absRoot, workFile)
	if err != nil {
		return err
	}
	if len(external) == 0 {
		if opts.Verbose {
			fmt.Fprintf(out, "no external modules found in %s\n", workFile)
		}
		return nil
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

	resolver := &remoteSHAResolver{
		runner: runner,
		ref:    ref,
		roots:  make(map[string]string),
		shas:   make(map[string]string),
	}

	updated := map[string]bool{}
	for _, m := range modules {
		changed, err := updateModuleDeps(ctx, absRoot, m, external, resolver, opts, out, runner)
		if err != nil {
			return err
		}
		if changed {
			updated[m.Dir] = true
		}
	}
	return tidyAfterUpdate(ctx, absRoot, updated, opts.options, out, runner)
}

// tidyAfterUpdate tidies the modules that go get ran in, since it leaves
// their go.sum untidy, and any others that opts.ModTidy selects.
func tidyAfterUpdate(ctx context.Context, absRoot string, updated map[string]bool, opts options, out io.Writer, runner cmdRunner) error {
	if opts.ModTidy == "" {
		opts.ModTidy = tidyNever
	}
	if len(updated) == 0 && opts.ModTidy == tidyNever {
		return nil
	}
	opts.CwdToGitToplevel = false
	opts.MustTidy = updated
	return tidyRepo(ctx, absRoot, opts, out, runner)
}

func locateGoWork(ctx context.Context, absRoot, explicit string, runner cmdRunner) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	candidate := filepath.Join(absRoot, "go.work")
	if _, err := os.Stat(candidate); err == nil {
		return candidate, nil
	}
	stdout, stderr, err := runner.Run(ctx, absRoot, nil, "go", "env", "GOWORK")
	if err != nil {
		return "", cmdError("go env GOWORK", absRoot, err, stderr)
	}
	return gowork.ParseEnv(absRoot, string(stdout))
}

// externalWorkspaceModules returns the modules that workFile uses from
// outside of absRoot, keyed by module path.
func externalWorkspaceModules(absRoot, workFile string) (map[string]externalModule, error) {
	mods, err := gowork.Modules(workFile)
	if err != nil {
		return nil, err
	}
	external := make(map[string]externalModule)
	for path, dir := range mods {
		if !gowork.IsSubdir(absRoot, dir) {
			external[path] = externalModule{Path: path, Dir: dir}
		}
	}
	return external, nil
}

type remoteSHAResolver struct {
	runner cmdRunner
	ref    string
	roots  map[string]string // module directory -> git repository root
	shas   map[string]string // git repository root -> SHA of ref on origin
}

func (r *remoteSHAResolver) repoRoot(ctx context.Context, dir string) string {
	if root, ok := r.roots[dir]; ok {
		return root
	}
	root := dir
	if stdout, _, err := r.runner.Run(ctx, dir, nil, "git", "rev-parse", "--show-toplevel"); err == nil {
		if top := strings.TrimSpace(string(stdout)); top != "" {
			root = top
		}
	}
	r.roots[dir] = root
	return root
}

func (r *remoteSHAResolver) latestSHA(ctx context.Context, dir string) (string, error) {
	root := r.repoRoot(ctx, dir)
	if sha, ok := r.shas[root]; ok {
		return sha, nil
	}
	stdout, stderr, err := r.runner.Run(ctx, dir, nil, "git", "ls-remote", "origin", r.ref)
	if err != nil {
		return "", cmdError("git ls-remote origin "+r.ref, dir, err, stderr)
	}
	sha, err := parseLsRemote(string(stdout), r.ref)
	if err != nil {
		return "", fmt.Errorf("git ls-remote origin %s in %s: %w", r.ref, dir, err)
	}
	r.shas[root] = sha
	return sha, nil
}

// parseLsRemote returns the SHA that git ls-remote reported for ref. Since
// ls-remote matches ref as a suffix, more than one ref may match: that is an
// error that lists them, so the caller can name the one they mean.
func parseLsRemote(out, ref string) (string, error) {
	var sha string
	var refs []string
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sha = fields[0]
		refs = append(refs, fields[1])
	}
	switch len(refs) {
	case 0:
		return "", fmt.Errorf("no ref matches %s", ref)
	case 1:
		return sha, nil
	}
	return "", fmt.Errorf("%s matches more than one ref, use one of: %s", ref, strings.Join(refs, ", "))
}

// updateModuleDeps runs go get in m for each of its direct requirements on
// an external module that is not at that module's latest SHA, and reports
// whether it did, or in a dry run would have.
func updateModuleDeps(
	ctx context.Context,
	absRoot string,
	m *moduleInfo,
	external map[string]externalModule,
	resolver *remoteSHAResolver,
	opts updateOptions,
	out io.Writer,
	runner cmdRunner,
) (bool, error) {
	relDir := displayDir(absRoot, m.Dir)
	var specs []string
	for _, req := range m.File.Require {
		if req.Indirect {
			continue
		}
		ext, ok := external[req.Mod.Path]
		if !ok {
			continue
		}
		sha, err := resolver.latestSHA(ctx, ext.Dir)
		if err != nil {
			return false, err
		}
		if !opts.Force && isVersionAtSHA(req.Mod.Version, sha) {
			if opts.Verbose {
				fmt.Fprintf(out, "ok: %s (%s): %s already at %s\n", relDir, m.Path, req.Mod.Path, req.Mod.Version)
			}
			continue
		}
		specs = append(specs, fmt.Sprintf("%s@%s", req.Mod.Path, sha))
	}
	if len(specs) == 0 {
		return false, nil
	}
	slices.Sort(specs)
	if opts.DryRun {
		fmt.Fprintf(out, "would run: go get %s in %s (%s)\n", strings.Join(specs, " "), relDir, m.Path)
		return true, nil
	}
	fmt.Fprintf(out, "updating %s (%s): %s\n", relDir, m.Path, strings.Join(specs, " "))
	args := make([]string, 0, 1+len(specs))
	args = append(args, "get")
	args = append(args, specs...)
	if _, stderr, err := runner.Run(ctx, m.Dir, moduleEnv, "go", args...); err != nil {
		return false, cmdError("go get", m.Dir, err, stderr)
	}
	return true, nil
}

func isVersionAtSHA(version, sha string) bool {
	if len(sha) < 12 {
		return version == sha
	}
	return strings.HasSuffix(strings.TrimSuffix(version, "+incompatible"), "-"+sha[:12])
}

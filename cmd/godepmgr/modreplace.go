// Copyright 2026 cloudeng llc. All rights reserved.
// Use of this source code is governed by the Apache-2.0
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"cloudeng.io/go/internal/gowork"
)

type modReplaceOptions struct {
	options
	Prefix string
	Pkg    string
	GoWork string
}

type goListPackage struct {
	ImportPath string   `json:"ImportPath"`
	Deps       []string `json:"Deps"`
}

func modReplaceRepo(ctx context.Context, root string, opts modReplaceOptions, out io.Writer, runner cmdRunner) error {
	if opts.Prefix == "" {
		return fmt.Errorf("--prefix is required")
	}
	pkgPattern := opts.Pkg
	if pkgPattern == "" {
		pkgPattern = "./..."
	}

	absDir, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolve dir %q: %w", root, err)
	}
	mod, err := parseModule(filepath.Join(absDir, "go.mod"))
	if err != nil {
		return err
	}

	workModules, workDir, err := loadWorkspaceModules(ctx, absDir, opts.GoWork, opts.Verbose, out, runner)
	if err != nil {
		return err
	}

	matchedDeps, err := listMatchedDeps(ctx, absDir, pkgPattern, opts.Prefix, runner)
	if err != nil {
		return err
	}
	if len(matchedDeps) == 0 {
		if opts.Verbose {
			fmt.Fprintf(out, "no transitively included packages found matching prefix %s\n", opts.Prefix)
		}
		return nil
	}

	if opts.Verbose {
		fmt.Fprintf(out, "transitive dependencies with prefix %q:\n", opts.Prefix)
		for _, dep := range matchedDeps {
			fmt.Fprintf(out, "  - %s\n", dep)
		}
	}

	inWorkspace := workspaceMatches(matchedDeps, workModules, workDir, mod.Path)
	if len(inWorkspace) == 0 {
		if opts.Verbose {
			fmt.Fprintln(out, "no matched dependencies belong to workspace modules")
		}
		return nil
	}

	return applyModReplaces(ctx, absDir, inWorkspace, opts.DryRun, out, runner)
}

func loadWorkspaceModules(ctx context.Context, absDir, explicitWork string, verbose bool, out io.Writer, runner cmdRunner) (map[string]string, string, error) {
	workFile, err := locateGoWork(ctx, absDir, explicitWork, runner)
	if err != nil {
		return nil, "", err
	}
	workModules, err := gowork.Modules(workFile)
	if err != nil {
		if workModules == nil {
			return nil, "", err
		}
		if verbose {
			fmt.Fprintf(out, "warning: %v\n", err)
		}
	}
	return workModules, filepath.Dir(workFile), nil
}

func listMatchedDeps(ctx context.Context, dir, pkgPattern, prefix string, runner cmdRunner) ([]string, error) {
	stdout, stderr, err := runner.Run(ctx, dir, nil, "go", "list", "-json", pkgPattern)
	if err != nil {
		return nil, cmdError("go list -json "+pkgPattern, dir, err, stderr)
	}
	decoder := json.NewDecoder(bytes.NewReader(stdout))
	seen := make(map[string]bool)
	for decoder.More() {
		var pkg goListPackage
		if err := decoder.Decode(&pkg); err != nil {
			return nil, fmt.Errorf("decode go list output in %s: %w", dir, err)
		}
		if strings.HasPrefix(pkg.ImportPath, prefix) {
			seen[pkg.ImportPath] = true
		}
		for _, dep := range pkg.Deps {
			if strings.HasPrefix(dep, prefix) {
				seen[dep] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

func workspaceMatches(matchedDeps []string, workModules map[string]string, workDir, selfModPath string) map[string]string {
	inWorkspace := make(map[string]string)
	for _, dep := range matchedDeps {
		for modPath, dir := range workModules {
			if modPath == selfModPath || !gowork.IsSubdir(workDir, dir) {
				continue
			}
			if dep == modPath || strings.HasPrefix(dep, modPath+"/") {
				inWorkspace[modPath] = dir
			}
		}
	}
	return inWorkspace
}

func applyModReplaces(ctx context.Context, absDir string, inWorkspace map[string]string, dryRun bool, out io.Writer, runner cmdRunner) error {
	var errs []error
	for _, modPath := range slices.Sorted(maps.Keys(inWorkspace)) {
		dir := inWorkspace[modPath]
		rp, err := filepath.Rel(absDir, dir)
		if err != nil {
			errs = append(errs, fmt.Errorf("relative path for %s: %w", dir, err))
			continue
		}
		spec := fmt.Sprintf("%s=%s", modPath, filepath.ToSlash(rp))
		if dryRun {
			fmt.Fprintf(out, "go mod edit --replace %s\n", spec)
			continue
		}
		if _, stderr, err := runner.Run(ctx, absDir, nil, "go", "mod", "edit", "--replace", spec); err != nil {
			errs = append(errs, cmdError("go mod edit --replace "+spec, absDir, err, stderr))
			continue
		}
		fmt.Fprintf(out, "applied: go mod edit --replace %s\n", spec)
	}
	return errors.Join(errs...)
}

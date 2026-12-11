// Copyright 2026 cloudeng llc. All rights reserved.
// Use of this source code is governed by the Apache-2.0
// license that can be found in the LICENSE file.

// Package gowork provides support for locating and reading go.work files
// shared by the commands in this module.
package gowork

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
)

// Find returns the go.work file that 'go env GOWORK' reports when run in dir.
func Find(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "env", "GOWORK")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go env GOWORK in %s: %w", dir, err)
	}
	return ParseEnv(dir, string(out))
}

// ParseEnv interprets the output of 'go env GOWORK' run in dir.
func ParseEnv(dir, out string) (string, error) {
	path := strings.TrimSpace(out)
	if path == "" || path == "off" {
		return "", fmt.Errorf("no go.work file found for %s", dir)
	}
	return path, nil
}

// Modules returns the module path and absolute directory of each module that
// workFile uses. A use directive whose go.mod cannot be read is reported in
// the returned error, which is returned along with the modules that could be.
func Modules(workFile string) (map[string]string, error) {
	data, err := os.ReadFile(workFile) //nolint:gosec // workFile is the user's go.work file
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", workFile, err)
	}
	wf, err := modfile.ParseWork(workFile, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", workFile, err)
	}
	workDir := filepath.Dir(workFile)
	modules := make(map[string]string, len(wf.Use))
	var errs []error
	for _, use := range wf.Use {
		dir := use.Path
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(workDir, dir)
		}
		dir = filepath.Clean(dir)
		modPath, err := ModulePath(dir)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		modules[modPath] = dir
	}
	return modules, errors.Join(errs...)
}

// ModulePath returns the module path declared by dir/go.mod.
func ModulePath(dir string) (string, error) {
	goMod := filepath.Join(dir, "go.mod")
	data, err := os.ReadFile(goMod) //nolint:gosec // dir comes from the user's go.work or repository
	if err != nil {
		return "", fmt.Errorf("read %s: %w", goMod, err)
	}
	f, err := modfile.Parse(goMod, data, nil)
	if err != nil {
		return "", fmt.Errorf("parse %s: %w", goMod, err)
	}
	if f.Module == nil {
		return "", fmt.Errorf("no module directive in %s", goMod)
	}
	return f.Module.Mod.Path, nil
}

// IsSubdir reports whether child is parent or lies beneath it. Both are made
// absolute and have symlinks resolved, so that the same directory reached by
// different paths compares equal.
func IsSubdir(parent, child string) bool {
	rel, err := filepath.Rel(canonical(parent), canonical(child))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// canonical returns path made absolute with symlinks resolved in its longest
// existing prefix, so that a path that does not exist yet is still comparable.
func canonical(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	rest := ""
	for dir := path; ; dir = filepath.Dir(dir) {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(resolved, rest)
		}
		if filepath.Dir(dir) == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

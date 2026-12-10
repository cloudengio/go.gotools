// Copyright 2026 cloudeng llc. All rights reserved.
// Use of this source code is governed by the Apache-2.0
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type runnerCall struct {
	dir  string
	args string
}

type runnerResult struct {
	stdout string
	stderr string
	err    error
}

type fakeRunner struct {
	calls   []runnerCall
	results map[runnerCall]runnerResult
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{results: map[runnerCall]runnerResult{}}
}

func (f *fakeRunner) expect(dir, args string, res runnerResult) {
	f.results[runnerCall{dir: dir, args: args}] = res
}

func (f *fakeRunner) Run(_ context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	call := runnerCall{dir: dir, args: name + " " + strings.Join(args, " ")}
	f.calls = append(f.calls, call)
	if res, ok := f.results[call]; ok {
		return []byte(res.stdout), []byte(res.stderr), res.err
	}
	return nil, nil, nil
}

func writeGoMod(t *testing.T, dir, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "go.mod")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDiscoverAndBuildGraph(t *testing.T) {
	root := t.TempDir()

	// Root module replaces nested app and sibling-under-root lib.
	writeGoMod(t, root, `module example.com/root

go 1.27

replace (
	example.com/root/app => ./app
	example.com/external => ../outside
	example.com/versioned v1.0.0 => example.com/versioned v1.0.1
)
`)
	writeGoMod(t, filepath.Join(root, "app"), `module example.com/root/app

go 1.27

replace example.com/root/lib => ../lib
`)
	writeGoMod(t, filepath.Join(root, "lib"), `module example.com/root/lib

go 1.27
`)
	// Skipped directories must be ignored.
	writeGoMod(t, filepath.Join(root, ".git", "hooks"), "module example.com/ignored\n")
	writeGoMod(t, filepath.Join(root, "vendor", "pkg"), "module example.com/ignored\n")
	writeGoMod(t, filepath.Join(root, "testdata", "mod"), "module example.com/ignored\n")

	modules, err := discoverModules(root)
	if err != nil {
		t.Fatalf("discoverModules: %v", err)
	}
	if len(modules) != 3 {
		t.Fatalf("got %d modules, want 3: %+v", len(modules), modules)
	}

	graph, err := buildGraph(root, modules)
	if err != nil {
		t.Fatalf("buildGraph: %v", err)
	}

	var gotOrder []string
	for _, scc := range graph.sccs {
		if len(scc) != 1 {
			t.Fatalf("expected acyclic SCCs of size 1, got %d", len(scc))
		}
		gotOrder = append(gotOrder, scc[0].Path)
	}
	wantOrder := []string{
		"example.com/root/lib",
		"example.com/root/app",
		"example.com/root",
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Errorf("topological order = %v, want %v", gotOrder, wantOrder)
	}
}

func TestBuildGraphCycle(t *testing.T) {
	root := t.TempDir()
	aDir := filepath.Join(root, "a")
	bDir := filepath.Join(root, "b")
	cDir := filepath.Join(root, "c")
	writeGoMod(t, aDir, "module example.com/a\nreplace example.com/b => ../b\n")
	writeGoMod(t, bDir, "module example.com/b\nreplace example.com/a => ../a\n")
	writeGoMod(t, cDir, "module example.com/c\nreplace example.com/a => ../a\n")

	modules, err := discoverModules(root)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := buildGraph(root, modules)
	if err != nil {
		t.Fatalf("buildGraph: %v", err)
	}
	// The {a, b} cycle SCC must come before c.
	if len(graph.sccs) != 2 || len(graph.sccs[0]) != 2 || len(graph.sccs[1]) != 1 || graph.sccs[1][0].Path != "example.com/c" {
		t.Fatalf("unexpected SCCs: %+v", graph.sccs)
	}
}

func TestTidyRepo(t *testing.T) {
	t.Run("tidies only modules with diff in topological order", func(t *testing.T) {
		root := t.TempDir()
		libDir := filepath.Join(root, "lib")
		appDir := filepath.Join(root, "app")
		otherDir := filepath.Join(root, "other")

		writeGoMod(t, libDir, "module example.com/lib\n")
		writeGoMod(t, appDir, "module example.com/app\nreplace example.com/lib => ../lib\n")
		writeGoMod(t, otherDir, "module example.com/other\n")

		runner := newFakeRunner()
		// lib needs tidy; app also needs tidy after lib; other is already tidy.
		runner.expect(libDir, "go mod tidy -diff", runnerResult{stdout: "--- a/go.mod\n+++ b/go.mod\n", err: errors.New("exit status 1")})
		runner.expect(appDir, "go mod tidy -diff", runnerResult{stdout: "--- a/go.sum\n+++ b/go.sum\n", err: errors.New("exit status 1")})

		var out bytes.Buffer
		if err := tidyRepo(t.Context(), root, options{Verbose: true}, &out, runner); err != nil {
			t.Fatalf("tidyRepo: %v", err)
		}

		wantCalls := []runnerCall{
			{dir: libDir, args: "go mod tidy -diff"},
			{dir: libDir, args: "go mod tidy"},
			{dir: appDir, args: "go mod tidy -diff"},
			{dir: appDir, args: "go mod tidy"},
			{dir: otherDir, args: "go mod tidy -diff"},
		}
		if !slices.Equal(runner.calls, wantCalls) {
			t.Errorf("calls = %+v, want %+v", runner.calls, wantCalls)
		}
		if !strings.Contains(out.String(), "tidying app (example.com/app) [dependency updated]") {
			t.Errorf("expected dependency updated note in output:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "ok: other (example.com/other)") {
			t.Errorf("expected up-to-date line for other in verbose output:\n%s", out.String())
		}
	})

	t.Run("dry run does not invoke go mod tidy", func(t *testing.T) {
		root := t.TempDir()
		libDir := filepath.Join(root, "lib")
		writeGoMod(t, libDir, "module example.com/lib\n")

		runner := newFakeRunner()
		runner.expect(libDir, "go mod tidy -diff", runnerResult{stdout: "--- a/go.mod\n", err: errors.New("exit status 1")})

		var out bytes.Buffer
		if err := tidyRepo(t.Context(), root, options{DryRun: true}, &out, runner); err != nil {
			t.Fatalf("tidyRepo: %v", err)
		}
		if len(runner.calls) != 1 {
			t.Errorf("expected only -diff call in dry-run, got %+v", runner.calls)
		}
		if !strings.Contains(out.String(), "would run: go mod tidy in lib (example.com/lib)") {
			t.Errorf("unexpected dry-run output:\n%s", out.String())
		}
	})

	t.Run("force runs go mod tidy without diff", func(t *testing.T) {
		root := t.TempDir()
		libDir := filepath.Join(root, "lib")
		writeGoMod(t, libDir, "module example.com/lib\n")

		runner := newFakeRunner()
		var out bytes.Buffer
		if err := tidyRepo(t.Context(), root, options{Force: true}, &out, runner); err != nil {
			t.Fatalf("tidyRepo: %v", err)
		}
		wantCalls := []runnerCall{{dir: libDir, args: "go mod tidy"}}
		if !slices.Equal(runner.calls, wantCalls) {
			t.Errorf("calls = %+v, want %+v", runner.calls, wantCalls)
		}
	})

	t.Run("diff error without diff output fails", func(t *testing.T) {
		root := t.TempDir()
		libDir := filepath.Join(root, "lib")
		writeGoMod(t, libDir, "module example.com/lib\n")

		runner := newFakeRunner()
		runner.expect(libDir, "go mod tidy -diff", runnerResult{stderr: "go.mod:1: syntax error", err: errors.New("exit status 1")})

		var out bytes.Buffer
		err := tidyRepo(t.Context(), root, options{}, &out, runner)
		if err == nil || !strings.Contains(err.Error(), "syntax error") {
			t.Fatalf("got error %v, want syntax error", err)
		}
	})

	t.Run("cyclic modules converge with fixed-point iteration", func(t *testing.T) {
		root := t.TempDir()
		aDir := filepath.Join(root, "a")
		bDir := filepath.Join(root, "b")
		writeGoMod(t, aDir, "module example.com/a\nreplace example.com/b => ../b\n")
		writeGoMod(t, bDir, "module example.com/b\nreplace example.com/a => ../a\n")

		// Pass 1: a needs tidy, b does not initially, then after a is tidied, b needs tidy.
		// Pass 2: a needs tidy again after b, b is clean.
		// Pass 3: both clean -> stops.
		seqRunner := &seqFakeRunner{
			responses: map[runnerCall][]runnerResult{
				{dir: aDir, args: "go mod tidy -diff"}: {
					{stdout: "--- a\n", err: errors.New("exit status 1")},
					{stdout: "--- a2\n", err: errors.New("exit status 1")},
					{},
				},
				{dir: bDir, args: "go mod tidy -diff"}: {
					{stdout: "--- b\n", err: errors.New("exit status 1")},
					{},
					{},
				},
			},
		}

		var out bytes.Buffer
		if err := tidyRepo(t.Context(), root, options{}, &out, seqRunner); err != nil {
			t.Fatalf("tidyRepo cycle: %v", err)
		}
		if seqRunner.tidyCount(aDir) != 2 || seqRunner.tidyCount(bDir) != 1 {
			t.Errorf("unexpected tidy counts: a=%d b=%d", seqRunner.tidyCount(aDir), seqRunner.tidyCount(bDir))
		}
	})
}

type seqFakeRunner struct {
	calls     []runnerCall
	responses map[runnerCall][]runnerResult
}

func (s *seqFakeRunner) Run(_ context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	call := runnerCall{dir: dir, args: name + " " + strings.Join(args, " ")}
	s.calls = append(s.calls, call)
	q := s.responses[call]
	if len(q) > 0 {
		res := q[0]
		s.responses[call] = q[1:]
		return []byte(res.stdout), []byte(res.stderr), res.err
	}
	return nil, nil, nil
}

func (s *seqFakeRunner) tidyCount(dir string) int {
	n := 0
	for _, c := range s.calls {
		if c.dir == dir && c.args == "go mod tidy" {
			n++
		}
	}
	return n
}

func TestTidyRepoRealModules(t *testing.T) {
	root := t.TempDir()
	libDir := filepath.Join(root, "lib")
	appDir := filepath.Join(root, "app")

	// lib has an unused require so go mod tidy needs to remove it.
	writeGoMod(t, libDir, "module example.com/lib\n\ngo 1.27\n\nrequire example.com/unused v1.0.0\n")
	if err := os.WriteFile(filepath.Join(libDir, "lib.go"), []byte("package lib\n\nfunc Hello() string { return \"hi\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// app imports lib via local replace, without requiring it in go.mod yet.
	writeGoMod(t, appDir, "module example.com/app\n\ngo 1.27\n\nreplace example.com/lib => ../lib\n")
	if err := os.WriteFile(filepath.Join(appDir, "main.go"), []byte("package main\n\nimport \"example.com/lib\"\n\nfunc main() { _ = lib.Hello() }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := tidyRepo(t.Context(), root, options{Verbose: true}, &out, execRunner{}); err != nil {
		t.Fatalf("tidyRepo real modules: %v\noutput:\n%s", err, out.String())
	}

	// Verify both modules are now tidy.
	var second bytes.Buffer
	if err := tidyRepo(t.Context(), root, options{Verbose: true}, &second, execRunner{}); err != nil {
		t.Fatalf("second tidyRepo: %v", err)
	}
	if strings.Contains(second.String(), "tidying ") {
		t.Errorf("expected all modules to be up-to-date on second run:\n%s", second.String())
	}
}

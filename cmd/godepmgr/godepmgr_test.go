// Copyright 2026 cloudeng llc. All rights reserved.
// Use of this source code is governed by the Apache-2.0
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cloudeng.io/cmdutil/subcmd"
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
	envs    map[runnerCall][]string // the env of the latest call
	results map[runnerCall]runnerResult
	queues  map[runnerCall][]runnerResult
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{
		results: map[runnerCall]runnerResult{},
		envs:    map[runnerCall][]string{},
		queues:  map[runnerCall][]runnerResult{},
	}
}

func (f *fakeRunner) expect(dir, args string, res runnerResult) {
	f.results[runnerCall{dir: dir, args: args}] = res
}

func (f *fakeRunner) expectSeq(dir, args string, res ...runnerResult) {
	key := runnerCall{dir: dir, args: args}
	f.queues[key] = append(f.queues[key], res...)
}

func (f *fakeRunner) Run(_ context.Context, dir string, env []string, name string, args ...string) ([]byte, []byte, error) {
	call := runnerCall{dir: dir, args: name + " " + strings.Join(args, " ")}
	f.calls = append(f.calls, call)
	f.envs[call] = env
	if q := f.queues[call]; len(q) > 0 {
		res := q[0]
		f.queues[call] = q[1:]
		return []byte(res.stdout), []byte(res.stderr), res.err
	}
	if res, ok := f.results[call]; ok {
		return []byte(res.stdout), []byte(res.stderr), res.err
	}
	return nil, nil, nil
}

func (f *fakeRunner) tidyCount(dir string) int {
	n := 0
	for _, c := range f.calls {
		if c.dir == dir && c.args == "go mod tidy" {
			n++
		}
	}
	return n
}

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeGoMod(t *testing.T, dir, content string) string {
	t.Helper()
	return writeFile(t, filepath.Join(dir, "go.mod"), content)
}

func TestDiscoverAndBuildGraph(t *testing.T) {
	root := t.TempDir()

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
		runner.expect(libDir, "go mod tidy -diff", runnerResult{stdout: "--- a/go.mod\n+++ b/go.mod\n", err: errors.New("exit status 1")})
		runner.expect(appDir, "go mod tidy -diff", runnerResult{stdout: "--- a/go.sum\n+++ b/go.sum\n", err: errors.New("exit status 1")})

		var out bytes.Buffer
		if err := tidyRepo(t.Context(), root, options{Verbose: true, ModTidy: tidyAlways}, &out, runner); err != nil {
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
}

func TestTidyRepoModes(t *testing.T) {
	t.Run("modreplace skips modules without replace directives", func(t *testing.T) {
		root := t.TempDir()
		libDir := filepath.Join(root, "lib")
		appDir := filepath.Join(root, "app")
		otherDir := filepath.Join(root, "other")

		writeGoMod(t, libDir, "module example.com/lib\n")
		writeGoMod(t, appDir, "module example.com/app\nreplace example.com/lib => ../lib\n")
		writeGoMod(t, otherDir, "module example.com/other\n")

		runner := newFakeRunner()
		runner.expect(libDir, "go mod tidy -diff", runnerResult{stdout: "--- a/go.mod\n", err: errors.New("exit status 1")})
		runner.expect(appDir, "go mod tidy -diff", runnerResult{stdout: "--- a/go.sum\n", err: errors.New("exit status 1")})

		var out bytes.Buffer
		if err := tidyRepo(t.Context(), root, options{Verbose: true, ModTidy: tidyModReplace}, &out, runner); err != nil {
			t.Fatalf("tidyRepo: %v", err)
		}
		for _, c := range runner.calls {
			if c.dir == otherDir {
				t.Errorf("unexpected command in module without replace directives: %+v", c)
			}
		}
		if !strings.Contains(out.String(), "skip (no replace): other (example.com/other)") {
			t.Errorf("expected skip message for other:\n%s", out.String())
		}
	})

	t.Run("never skips all modules", func(t *testing.T) {
		root := t.TempDir()
		libDir := filepath.Join(root, "lib")
		writeGoMod(t, libDir, "module example.com/lib\nreplace example.com/x => ../x\n")

		runner := newFakeRunner()
		var out bytes.Buffer
		if err := tidyRepo(t.Context(), root, options{ModTidy: tidyNever}, &out, runner); err != nil {
			t.Fatalf("tidyRepo: %v", err)
		}
		if len(runner.calls) != 0 {
			t.Errorf("expected no calls when ModTidy=never, got %+v", runner.calls)
		}
	})
}

func TestTidyRepoOptions(t *testing.T) {

	t.Run("dry run does not invoke go mod tidy", func(t *testing.T) {
		root := t.TempDir()
		libDir := filepath.Join(root, "lib")
		writeGoMod(t, libDir, "module example.com/lib\n")

		runner := newFakeRunner()
		runner.expect(libDir, "go mod tidy -diff", runnerResult{stdout: "--- a/go.mod\n", err: errors.New("exit status 1")})

		var out bytes.Buffer
		if err := tidyRepo(t.Context(), root, options{DryRun: true, ModTidy: tidyAlways}, &out, runner); err != nil {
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
		if err := tidyRepo(t.Context(), root, options{Force: true, ModTidy: tidyAlways}, &out, runner); err != nil {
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
		err := tidyRepo(t.Context(), root, options{ModTidy: tidyAlways}, &out, runner)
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

		runner := newFakeRunner()
		runner.expectSeq(aDir, "go mod tidy -diff",
			runnerResult{stdout: "--- a\n", err: errors.New("exit status 1")},
			runnerResult{stdout: "--- a2\n", err: errors.New("exit status 1")},
			runnerResult{},
		)
		runner.expectSeq(bDir, "go mod tidy -diff",
			runnerResult{stdout: "--- b\n", err: errors.New("exit status 1")},
			runnerResult{},
			runnerResult{},
		)

		var out bytes.Buffer
		if err := tidyRepo(t.Context(), root, options{}, &out, runner); err != nil {
			t.Fatalf("tidyRepo cycle: %v", err)
		}
		if runner.tidyCount(aDir) != 2 || runner.tidyCount(bDir) != 1 {
			t.Errorf("unexpected tidy counts: a=%d b=%d", runner.tidyCount(aDir), runner.tidyCount(bDir))
		}
	})
}

func TestTidyRepoRealModules(t *testing.T) {
	root := t.TempDir()
	libDir := filepath.Join(root, "lib")
	appDir := filepath.Join(root, "app")

	writeGoMod(t, libDir, "module example.com/lib\n\ngo 1.27\n\nrequire example.com/unused v1.0.0\n")
	writeFile(t, filepath.Join(libDir, "lib.go"), "package lib\n\nfunc Hello() string { return \"hi\" }\n")

	writeGoMod(t, appDir, "module example.com/app\n\ngo 1.27\n\nreplace example.com/lib => ../lib\n")
	writeFile(t, filepath.Join(appDir, "main.go"), "package main\n\nimport \"example.com/lib\"\n\nfunc main() { _ = lib.Hello() }\n")

	var out bytes.Buffer
	if err := tidyRepo(t.Context(), root, options{Verbose: true}, &out, execRunner{}); err != nil {
		t.Fatalf("tidyRepo real modules: %v\noutput:\n%s", err, out.String())
	}

	var second bytes.Buffer
	if err := tidyRepo(t.Context(), root, options{Verbose: true}, &second, execRunner{}); err != nil {
		t.Fatalf("second tidyRepo: %v", err)
	}
	if strings.Contains(second.String(), "tidying ") {
		t.Errorf("expected all modules to be up-to-date on second run:\n%s", second.String())
	}
}

func TestUpdateLatestRepo(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "citools")
	pkgsRoot := filepath.Join(base, "go.pkgs")
	cmdutilDir := filepath.Join(pkgsRoot, "cmdutil")
	algoDir := filepath.Join(pkgsRoot, "algo")
	macosDir := filepath.Join(base, "go.macos")

	writeGoMod(t, cmdutilDir, "module cloudeng.io/cmdutil\n\ngo 1.27\n")
	writeGoMod(t, algoDir, "module cloudeng.io/algo\n\ngo 1.27\n")
	writeGoMod(t, macosDir, "module cloudeng.io/macos\n\ngo 1.27\n")

	// Internal modules in repo.
	pconnDir := filepath.Join(repo, "pconn")
	ghprDir := filepath.Join(repo, "ghpr")
	writeGoMod(t, pconnDir, `module cloudeng.io/citools/pconn

go 1.27

require (
	cloudeng.io/cmdutil v0.0.0-20261128182720-0bd27e24c402
	cloudeng.io/algo v0.0.0-20261209000000-111122223333
	cloudeng.io/macos v0.0.0-20261101000000-aaaaaaaaaaaa // indirect
	cloudeng.io/citools/ghpr v0.0.0-20261101000000-bbbbbbbbbbbb
)
`)
	writeGoMod(t, ghprDir, `module cloudeng.io/citools/ghpr

go 1.27

require cloudeng.io/cmdutil v0.0.0-20261209000000-111122223333
`)

	writeFile(t, filepath.Join(repo, "go.work"), `go 1.27

use (
	../go.pkgs/cmdutil
	../go.pkgs/algo
	../go.macos
	./pconn
	./ghpr
)
`)

	const latestPkgsSHA = "1111222233334444555566667777888899990000"

	runner := newFakeRunner()
	runner.expect(cmdutilDir, "git rev-parse --show-toplevel", runnerResult{stdout: pkgsRoot + "\n"})
	runner.expect(algoDir, "git rev-parse --show-toplevel", runnerResult{stdout: pkgsRoot + "\n"})
	runner.expect(cmdutilDir, "git ls-remote origin HEAD", runnerResult{stdout: latestPkgsSHA + "\tHEAD\n"})

	var out bytes.Buffer
	opts := updateOptions{options: options{Verbose: true}}
	if err := updateLatestRepo(t.Context(), repo, opts, &out, runner); err != nil {
		t.Fatalf("updateLatestRepo: %v", err)
	}

	// pconn should update cmdutil (algo is already at 111122223333, macos is indirect, ghpr is internal).
	// ghpr is already at 111122223333.
	wantGet := runnerCall{dir: pconnDir, args: "go get cloudeng.io/cmdutil@" + latestPkgsSHA}
	if !slices.Contains(runner.calls, wantGet) {
		t.Errorf("expected %+v in calls, got %+v", wantGet, runner.calls)
	}
	checkUpdatedModuleTidied(t, runner, wantGet, pconnDir, ghprDir)
	for _, c := range runner.calls {
		if c.dir == ghprDir && strings.HasPrefix(c.args, "go get ") {
			t.Errorf("unexpected go get in up-to-date ghpr: %+v", c)
		}
		if strings.Contains(c.args, "cloudeng.io/macos") {
			t.Errorf("indirect dependency cloudeng.io/macos should not be updated: %+v", c)
		}
	}
	// git ls-remote should only be called once for go.pkgs (cached by repo root).
	lsRemoteCount := 0
	for _, c := range runner.calls {
		if strings.HasPrefix(c.args, "git ls-remote ") {
			lsRemoteCount++
		}
	}
	if lsRemoteCount != 1 {
		t.Errorf("expected 1 git ls-remote call for go.pkgs, got %d", lsRemoteCount)
	}

	// Verify ModTidy: tidyModReplace runs go mod tidy -diff only on modules with replace directives.
	writeGoMod(t, pconnDir, `module cloudeng.io/citools/pconn

go 1.27

require cloudeng.io/cmdutil v0.0.0-20261209000000-111122223333

replace cloudeng.io/local => ./local
`)
	tidyRunner := newFakeRunner()
	tidyRunner.expect(cmdutilDir, "git rev-parse --show-toplevel", runnerResult{stdout: pkgsRoot + "\n"})
	tidyRunner.expect(cmdutilDir, "git ls-remote origin HEAD", runnerResult{stdout: latestPkgsSHA + "\tHEAD\n"})
	tidyRunner.expect(pconnDir, "go mod tidy -diff", runnerResult{stdout: "--- a/go.sum\n", err: errors.New("exit status 1")})
	out.Reset()
	if err := updateLatestRepo(t.Context(), repo, updateOptions{options: options{ModTidy: tidyModReplace}}, &out, tidyRunner); err != nil {
		t.Fatalf("updateLatestRepo with modreplace: %v", err)
	}
	if tidyRunner.tidyCount(pconnDir) != 1 || tidyRunner.tidyCount(ghprDir) != 0 {
		t.Errorf("unexpected tidy counts: pconn=%d ghpr=%d", tidyRunner.tidyCount(pconnDir), tidyRunner.tidyCount(ghprDir))
	}
}

func TestCLIDispatchHelp(t *testing.T) {
	cli := createCLI(&GlobalFlags{})
	var out bytes.Buffer
	cli.SetOutput(&out)
	if err := cli.DispatchWithArgs(t.Context(), "godepmgr", "help"); err != nil && !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("help failed: %v", err)
	}
	for _, want := range []string{"modreplace", "modtidy", "update-latest"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help output missing %q:\n%s", want, out.String())
		}
	}
}

func TestResolveRepoRoot(t *testing.T) {
	sub := filepath.Join(t.TempDir(), "a", "b")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	top := filepath.Dir(filepath.Dir(sub))

	runner := newFakeRunner()
	runner.expect(sub, "git rev-parse --show-toplevel", runnerResult{stdout: top + "\n"})

	got, err := resolveRepoRoot(t.Context(), sub, true, runner)
	if err != nil {
		t.Fatalf("resolveRepoRoot(true): %v", err)
	}
	if got != top {
		t.Errorf("got %q, want %q", got, top)
	}

	gotNoTop, err := resolveRepoRoot(t.Context(), sub, false, runner)
	if err != nil {
		t.Fatalf("resolveRepoRoot(false): %v", err)
	}
	if gotNoTop != sub {
		t.Errorf("got %q, want %q", gotNoTop, sub)
	}
}

func TestCLIFlagDefaultsAndEnum(t *testing.T) {
	var gf GlobalFlags
	subcmd.NewFlagSet().MustRegisterFlagStruct(&gf, nil, nil)
	if !gf.CwdToGitToplevel {
		t.Error("--cwd-to-git-toplevel does not default to true")
	}

	var mf ModTidyFlags
	subcmd.NewFlagSet().MustRegisterFlagStruct(&mf, nil, nil)
	if mf.ModTidy.Value != tidyModReplace {
		t.Errorf("modtidy --mod-tidy default = %q, want %q", mf.ModTidy.Value, tidyModReplace)
	}

	var uf UpdateLatestFlags
	subcmd.NewFlagSet().MustRegisterFlagStruct(&uf, nil, nil)
	if uf.ModTidy.Value != tidyNever {
		t.Errorf("update-latest --mod-tidy default = %q, want %q", uf.ModTidy.Value, tidyNever)
	}

	cli := createCLI(&GlobalFlags{})
	var out bytes.Buffer
	cli.SetOutput(&out)
	if err := cli.DispatchWithArgs(t.Context(), "godepmgr", "modtidy", "--mod-tidy=invalid"); err == nil {
		t.Fatal("expected error for invalid --mod-tidy value")
	}
}

func TestParseLsRemote(t *testing.T) {
	if sha, err := parseLsRemote("abc\tHEAD\n", "HEAD"); err != nil || sha != "abc" {
		t.Errorf("got %q, %v", sha, err)
	}
	_, err := parseLsRemote("abc\trefs/heads/main\ndef\trefs/tags/main\n", "main")
	if err == nil || !strings.Contains(err.Error(), "refs/heads/main, refs/tags/main") {
		t.Errorf("expected an ambiguity error listing both refs, got %v", err)
	}
	if _, err := parseLsRemote("", "nope"); err == nil {
		t.Error("expected an error when no ref matches")
	}
}

func TestResolverCachesRepoRoot(t *testing.T) {
	runner := newFakeRunner()
	runner.expect("/w/pkgs/a", "git rev-parse --show-toplevel", runnerResult{stdout: "/w/pkgs\n"})
	runner.expect("/w/pkgs/a", "git ls-remote origin HEAD", runnerResult{stdout: "abc\tHEAD\n"})
	r := &remoteSHAResolver{runner: runner, ref: "HEAD", roots: map[string]string{}, shas: map[string]string{}}
	for range 3 {
		if sha, err := r.latestSHA(t.Context(), "/w/pkgs/a"); err != nil || sha != "abc" {
			t.Fatalf("got %q, %v", sha, err)
		}
	}
	if len(runner.calls) != 2 {
		t.Errorf("expected one rev-parse and one ls-remote, got %+v", runner.calls)
	}
}

func TestModReplaceIgnoresVersionReplaces(t *testing.T) {
	root := t.TempDir()
	verDir := filepath.Join(root, "ver")
	dirDir := filepath.Join(root, "dir")
	writeGoMod(t, verDir, "module example.com/ver\n\ngo 1.27\n\nreplace example.com/x => example.com/y v1.0.0\n")
	writeGoMod(t, dirDir, "module example.com/dir\n\ngo 1.27\n\nreplace example.com/x => ../../elsewhere\n")
	runner := newFakeRunner()
	runner.expect(dirDir, "go mod tidy -diff", runnerResult{stdout: "diff", err: errors.New("exit status 1")})
	runner.expect(verDir, "go mod tidy -diff", runnerResult{stdout: "diff", err: errors.New("exit status 1")})
	var out bytes.Buffer
	if err := tidyRepo(t.Context(), root, options{ModTidy: tidyModReplace}, &out, runner); err != nil {
		t.Fatal(err)
	}
	if runner.tidyCount(dirDir) != 1 || runner.tidyCount(verDir) != 0 {
		t.Errorf("tidy counts: dir=%d ver=%d, want 1 and 0", runner.tidyCount(dirDir), runner.tidyCount(verDir))
	}
}

func TestUpdateLatestDryRunReportsTidy(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	libDir := filepath.Join(base, "lib")
	appDir := filepath.Join(repo, "app")
	writeGoMod(t, libDir, "module example.com/lib\n\ngo 1.27\n")
	writeGoMod(t, appDir, "module example.com/app\n\ngo 1.27\n\nrequire example.com/lib v0.0.0-20260101000000-000000000000\n")
	writeFile(t, filepath.Join(repo, "go.work"), "go 1.27\n\nuse (\n\t../lib\n\t./app\n)\n")
	runner := newFakeRunner()
	runner.expect(libDir, "git ls-remote origin HEAD", runnerResult{stdout: "1234567890ab1234567890ab1234567890ab1234\tHEAD\n"})
	var out bytes.Buffer
	opts := updateOptions{options: options{DryRun: true}}
	if err := updateLatestRepo(t.Context(), repo, opts, &out, runner); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"would run: go get example.com/lib@", "would run: go mod tidy in app"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	for _, c := range runner.calls {
		if strings.HasPrefix(c.args, "go get") || c.args == "go mod tidy" {
			t.Errorf("a dry run ran %+v", c)
		}
	}
}

// checkUpdatedModuleTidied checks that go get and go mod tidy run outside
// workspace mode, so that checksums go to the module's go.sum, and that a
// module that go get ran in is tidied even with the default --mod-tidy=never.
func checkUpdatedModuleTidied(t *testing.T, runner *fakeRunner, wantGet runnerCall, pconnDir, ghprDir string) {
	t.Helper()
	if env := runner.envs[wantGet]; !slices.Equal(env, moduleEnv) {
		t.Errorf("go get env: got %v, want %v", env, moduleEnv)
	}
	tidyDiff := runnerCall{dir: pconnDir, args: "go mod tidy -diff"}
	if !slices.Contains(runner.calls, tidyDiff) {
		t.Errorf("expected the updated module to be checked for tidying, got %+v", runner.calls)
	}
	if env := runner.envs[tidyDiff]; !slices.Equal(env, moduleEnv) {
		t.Errorf("go mod tidy -diff env: got %v, want %v", env, moduleEnv)
	}
	for _, c := range runner.calls {
		if c.dir == ghprDir && strings.HasPrefix(c.args, "go mod tidy") {
			t.Errorf("ghpr was not updated and should not be tidied: %+v", c)
		}
	}
}

func TestModReplaceRepo(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	appDir := filepath.Join(ws, "app")
	libDir := filepath.Join(ws, "lib")
	unusedDir := filepath.Join(ws, "unused")
	outsideDir := filepath.Join(base, "outside")

	writeGoMod(t, appDir, "module example.com/ws/app\n\ngo 1.27\n")
	writeGoMod(t, libDir, "module example.com/ws/lib\n\ngo 1.27\n")
	writeGoMod(t, unusedDir, "module example.com/ws/unused\n\ngo 1.27\n")
	writeGoMod(t, outsideDir, "module example.com/outside\n\ngo 1.27\n")
	writeFile(t, filepath.Join(ws, "go.work"), "go 1.27\n\nuse (\n\t./app\n\t./lib\n\t./unused\n\t../outside\n)\n")

	listJSON := `{"ImportPath":"example.com/ws/app","Deps":["example.com/ws/lib/sub","example.com/outside/pkg","fmt"]}`

	t.Run("requires prefix", func(t *testing.T) {
		var out bytes.Buffer
		err := modReplaceRepo(t.Context(), appDir, modReplaceOptions{}, &out, newFakeRunner())
		if err == nil || !strings.Contains(err.Error(), "--prefix") {
			t.Fatalf("expected --prefix error, got %v", err)
		}
	})

	t.Run("dry run prints go mod edit commands without running them", func(t *testing.T) {
		runner := newFakeRunner()
		runner.expect(appDir, "go env GOWORK", runnerResult{stdout: filepath.Join(ws, "go.work") + "\n"})
		runner.expect(appDir, "go list -json ./...", runnerResult{stdout: listJSON})

		var out bytes.Buffer
		opts := modReplaceOptions{
			options: options{DryRun: true},
			Prefix:  "example.com/",
		}
		if err := modReplaceRepo(t.Context(), appDir, opts, &out, runner); err != nil {
			t.Fatalf("modReplaceRepo dry-run: %v", err)
		}
		want := "go mod edit --replace example.com/ws/lib=../lib\n"
		if out.String() != want {
			t.Errorf("got %q, want %q", out.String(), want)
		}
		for _, c := range runner.calls {
			if strings.HasPrefix(c.args, "go mod edit") {
				t.Errorf("dry run executed %+v", c)
			}
		}
	})

	t.Run("applies replace for matching workspace modules", func(t *testing.T) {
		runner := newFakeRunner()
		runner.expect(appDir, "go env GOWORK", runnerResult{stdout: filepath.Join(ws, "go.work") + "\n"})
		runner.expect(appDir, "go list -json ./...", runnerResult{stdout: listJSON})

		var out bytes.Buffer
		opts := modReplaceOptions{
			Prefix: "example.com/",
		}
		if err := modReplaceRepo(t.Context(), appDir, opts, &out, runner); err != nil {
			t.Fatalf("modReplaceRepo apply: %v", err)
		}
		wantCall := runnerCall{dir: appDir, args: "go mod edit --replace example.com/ws/lib=../lib"}
		if !slices.Contains(runner.calls, wantCall) {
			t.Errorf("expected %+v in calls, got %+v", wantCall, runner.calls)
		}
		if !strings.Contains(out.String(), "applied: go mod edit --replace example.com/ws/lib=../lib") {
			t.Errorf("unexpected output:\n%s", out.String())
		}
	})
}

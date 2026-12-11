// Copyright 2026 cloudeng llc. All rights reserved.
// Use of this source code is governed by the Apache-2.0
// license that can be found in the LICENSE file.

package gowork_test

import (
	"os"
	"path/filepath"
	"testing"

	"cloudeng.io/go/internal/gowork"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestModules(t *testing.T) {
	root := t.TempDir()
	abs := filepath.Join(t.TempDir(), "abs")
	write(t, filepath.Join(root, "a", "go.mod"), "module example.com/a\n")
	write(t, filepath.Join(abs, "go.mod"), "module example.com/abs\n")
	write(t, filepath.Join(root, "go.work"), "go 1.27\n\nuse (\n\t./a\n\t./missing\n\t"+abs+"\n)\n")

	mods, err := gowork.Modules(filepath.Join(root, "go.work"))
	if err == nil {
		t.Error("expected an error for the use directive without a go.mod")
	}
	if got, want := mods["example.com/a"], filepath.Join(root, "a"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := mods["example.com/abs"]; got != abs {
		t.Errorf("got %q, want %q", got, abs)
	}
	if len(mods) != 2 {
		t.Errorf("got %v, want 2 modules", mods)
	}
}

func TestIsSubdir(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skip("symlinks not supported:", err)
	}
	for _, tc := range []struct {
		parent, child string
		want          bool
	}{
		{root, root, true},
		{root, sub, true},
		{sub, root, false},
		{link, sub, true},                        // parent via a symlink
		{root, filepath.Join(link, "sub"), true}, // child via a symlink
		{root, filepath.Join(root, "..x"), true}, // a name starting with .. is not a parent
		{root, filepath.Dir(root), false},
	} {
		if got := gowork.IsSubdir(tc.parent, tc.child); got != tc.want {
			t.Errorf("IsSubdir(%q, %q) = %v, want %v", tc.parent, tc.child, got, tc.want)
		}
	}
}

func TestParseEnv(t *testing.T) {
	for _, out := range []string{"", "off\n", "  \n"} {
		if _, err := gowork.ParseEnv("d", out); err == nil {
			t.Errorf("ParseEnv(%q): expected an error", out)
		}
	}
	if got, err := gowork.ParseEnv("d", "/x/go.work\n"); err != nil || got != "/x/go.work" {
		t.Errorf("got %q, %v", got, err)
	}
}

// Copyright 2026 cloudeng llc. All rights reserved.
// Use of this source code is governed by the Apache-2.0
// license that can be found in the LICENSE file.

// Usage of godepmgr
//
//	manage dependencies across multi-module Go repositories
//
//	      modtidy - run go mod tidy in dependency order across local replace directives
//	update-latest - update external go.work dependencies to their latest GitHub commit
//
// global flags: [--cwd-to-git-toplevel=true --dry-run=false --force=false --verbose=false]
//
//	-cwd-to-git-toplevel
//	  run from the git repository top-level directory (default true)
//	-dry-run
//	  report what would be done without modifying any files; each module is
//	  checked against its dependencies as they are now, so modules that would
//	  only need tidying after a dependency is tidied are not reported
//	-force
//	  perform updates even if modules appear up to date
//	-verbose
//	  print detailed progress and diffs
package main

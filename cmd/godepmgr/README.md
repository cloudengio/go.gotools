# [cloudeng.io/go/cmd/godepmgr](https://pkg.go.dev/cloudeng.io/go/cmd/godepmgr?tab=doc)


Usage of `godepmgr`

    manage dependencies across multi-module Go repositories

          modtidy - run go mod tidy in dependency order across local replace directives
    update-latest - update external go.work dependencies to their latest GitHub commit

global flags: [--cwd-to-git-toplevel=true --dry-run=false --force=false
--verbose=false]

    -cwd-to-git-toplevel
      run from the git repository top-level directory (default true)
    -dry-run
      report what would be done without modifying any files; each module is
      checked against its dependencies as they are now, so modules that would
      only need tidying after a dependency is tidied are not reported
    -force
      perform updates even if modules appear up to date
    -verbose
      print detailed progress and diffs

`godepmgr` manages dependencies across multi-module Go repositories.



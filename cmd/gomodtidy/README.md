# [cloudeng.io/go/cmd/gomodtidy](https://pkg.go.dev/cloudeng.io/go/cmd/gomodtidy?tab=doc)
[![CircleCI](https://circleci.com/gh/cloudengio/go.gotools.svg?style=svg)](https://circleci.com/gh/cloudengio/go.gotools) [![Go Report Card](https://goreportcard.com/badge/cloudeng.io/go/cmd/gomodtidy)](https://goreportcard.com/report/cloudeng.io/go/cmd/gomodtidy)


# Usage of main.cliFlags

    -dry-run
      	report which modules would be tidied without modifying any files
    -force
      	run go mod tidy even if go mod tidy -diff reports no changes
    -verbose
      	print detailed progress and diffs

`gomodtidy` scans a repository for multiple and nested go.mod files, builds
a dependency graph from local replace directives within the repository,
and runs 'go mod tidy' in topological order for any module that needs it.



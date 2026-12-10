# [cloudeng.io/go/cmd/gomodreplace](https://pkg.go.dev/cloudeng.io/go/cmd/gomodreplace?tab=doc)
[![CircleCI](https://circleci.com/gh/cloudengio/go.gotools.svg?style=svg)](https://circleci.com/gh/cloudengio/go.gotools) [![Go Report Card](https://goreportcard.com/badge/cloudeng.io/go/cmd/gomodreplace)](https://goreportcard.com/report/cloudeng.io/go/cmd/gomodreplace)


Usage of
/Users/cnicolaou/Library/Caches/go-build/a0/a05cb479ae5b8f273b596dba3474d7770b7dba255ba55f683405833be11b1f03-d/gomodreplace:

    -apply
      	apply the go mod edit commands
    -pkg string
      	package path passed to go list (default "./...")
    -prefix string
      	import path prefix to match (required)

This tool identifies transitive dependencies matching a specified import
path prefix and suggests 'go mod edit --replace' directives for any that
belong to workspace modules. It is intended to be used in a repository with
a go.work file and multiple go modules to replace dependencies with local
versions during CI testing to avoid multiple rounds go get updates and
commits.



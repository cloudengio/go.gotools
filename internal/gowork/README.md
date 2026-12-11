# Package [cloudeng.io/go/internal/gowork](https://pkg.go.dev/cloudeng.io/go/internal/gowork?tab=doc)

```go
import cloudeng.io/go/internal/gowork
```

Package gowork provides support for locating and reading go.work files
shared by the commands in this module.

## Functions
### Func Find
```go
func Find(ctx context.Context, dir string) (string, error)
```
Find returns the go.work file that 'go env GOWORK' reports when run in dir.

### Func IsSubdir
```go
func IsSubdir(parent, child string) bool
```
IsSubdir reports whether child is parent or lies beneath it. Both are made
absolute and have symlinks resolved, so that the same directory reached by
different paths compares equal.

### Func ModulePath
```go
func ModulePath(dir string) (string, error)
```
ModulePath returns the module path declared by dir/go.mod.

### Func Modules
```go
func Modules(workFile string) (map[string]string, error)
```
Modules returns the module path and absolute directory of each module that
workFile uses. A use directive whose go.mod cannot be read is reported in
the returned error, which is returned along with the modules that could be.

### Func ParseEnv
```go
func ParseEnv(dir, out string) (string, error)
```
ParseEnv interprets the output of 'go env GOWORK' run in dir.





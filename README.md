# gomodrename

A CLI tool to rename or relocate a Go module by updating its module path and rewriting all import statements.

## Features

- Updates the module path in `go.mod`
- Rewrites import statements across all `.go` files
- Supports dry-run mode to preview changes
- Shows unified diffs with color highlighting
- Automatically runs `goimports` after updating files
- Skips `.git`, `vendor`, and `testdata` directories

## Installation

```bash
go install github.com/riadafridishibly/gomodrename@latest
```

## Usage

```bash
gomodrename [flags] <new-module-path>
```

### Flags

- `-n, --dry-run` - Print what would change without modifying files
- `--diff` - Show unified diff of changes (implies `--dry-run`)

## Examples

### Rename a module

```bash
gomodrename github.com/username/newproject
```

### Preview changes without modifying files

```bash
gomodrename --dry-run github.com/username/newproject
```

### Show unified diff of changes

```bash
gomodrename --diff github.com/username/newproject
```

## How it works

1. Reads the current module path from `go.mod`
2. Walks through the directory tree to find all `.go` files
3. Rewrites any import statements that reference the old module path
4. Updates the module statement in `go.mod`
5. Runs `goimports` on all modified files

## Requirements

- Go 1.25.6 or later
- `goimports` for post-processing (optional, installed via `go install golang.org/x/tools/cmd/goimports@latest`)

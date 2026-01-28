package main

import (
	"flag"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
)

func main() {
	dryRun := flag.Bool("dry-run", false, "print what would change without modifying files")
	flag.BoolVar(dryRun, "n", false, "shorthand for --dry-run")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: gomodrename [flags] <new-module-path>\n\nFlags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(1)
	}
	if err := run(flag.Arg(0), *dryRun); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(newModPath string, dryRun bool) error {
	goModData, err := os.ReadFile("go.mod")
	if err != nil {
		return fmt.Errorf("reading go.mod: %w", err)
	}
	modFile, err := modfile.Parse("go.mod", goModData, nil)
	if err != nil {
		return fmt.Errorf("parsing go.mod: %w", err)
	}
	oldModPath := modFile.Module.Mod.Path
	if oldModPath == newModPath {
		fmt.Println("old and new module paths are the same; nothing to do")
		return nil
	}

	// Collect .go files, skipping common non-source directories.
	var goFiles []string
	skipDirs := map[string]bool{".git": true, "vendor": true, "testdata": true}
	err = filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && skipDirs[d.Name()] {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(path, ".go") {
			goFiles = append(goFiles, path)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("walking directory: %w", err)
	}

	// Rewrite imports in each .go file.
	var changed []string
	for _, path := range goFiles {
		ok, err := processFile(path, oldModPath, newModPath, dryRun)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: skipping %s: %v\n", path, err)
			continue
		}
		if ok {
			changed = append(changed, path)
		}
	}

	// Update go.mod.
	if !dryRun {
		if err := updateGoMod(modFile, newModPath); err != nil {
			return err
		}
	}
	fmt.Printf("updated go.mod: %s -> %s\n", oldModPath, newModPath)

	if len(changed) > 0 {
		fmt.Printf("rewrote imports in %d file(s)\n", len(changed))
		if !dryRun {
			if err := runGoimports(changed); err != nil {
				fmt.Fprintf(os.Stderr, "warning: goimports: %v\n", err)
			}
		}
	}
	return nil
}

// rewriteImportPath returns the rewritten import path, or "" if no rewrite is needed.
func rewriteImportPath(importPath, oldModPath, newModPath string) string {
	if importPath == oldModPath {
		return newModPath
	}
	if strings.HasPrefix(importPath, oldModPath+"/") {
		return newModPath + importPath[len(oldModPath):]
	}
	return ""
}

// processFile rewrites imports in a single .go file. Returns true if the file was (or would be) modified.
func processFile(filePath, oldModPath, newModPath string, dryRun bool) (bool, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filePath, nil, parser.ParseComments)
	if err != nil {
		return false, err
	}

	modified := false
	for _, imp := range f.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		newPath := rewriteImportPath(importPath, oldModPath, newModPath)
		if newPath != "" {
			if dryRun {
				fmt.Printf("  %s: %s -> %s\n", filePath, importPath, newPath)
			}
			imp.Path.Value = strconv.Quote(newPath)
			modified = true
		}
	}

	if !modified {
		return false, nil
	}

	if dryRun {
		return true, nil
	}

	out, err := os.Create(filePath)
	if err != nil {
		return false, fmt.Errorf("opening file for writing: %w", err)
	}
	defer out.Close()

	if err := format.Node(out, fset, f); err != nil {
		return false, fmt.Errorf("writing formatted file: %w", err)
	}
	return true, nil
}

func updateGoMod(f *modfile.File, newModPath string) error {
	if err := f.AddModuleStmt(newModPath); err != nil {
		return fmt.Errorf("setting module path: %w", err)
	}
	data, err := f.Format()
	if err != nil {
		return fmt.Errorf("formatting go.mod: %w", err)
	}
	if err := os.WriteFile("go.mod", data, 0644); err != nil {
		return fmt.Errorf("writing go.mod: %w", err)
	}
	return nil
}

func runGoimports(files []string) error {
	args := append([]string{"-w"}, files...)
	cmd := exec.Command("goimports", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if _, ok := err.(*exec.Error); ok {
			return fmt.Errorf("goimports not found; run 'go install golang.org/x/tools/cmd/goimports@latest' to install")
		}
		return err
	}
	return nil
}

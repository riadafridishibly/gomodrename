package main

import (
	"bytes"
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

// ANSI color codes.
const (
	colorReset = "\033[0m"
	colorRed   = "\033[31m"
	colorGreen = "\033[32m"
	colorCyan  = "\033[36m"
	colorBold  = "\033[1m"
)

var useColor bool

func main() {
	dryRun := flag.Bool("dry-run", false, "print what would change without modifying files")
	flag.BoolVar(dryRun, "n", false, "shorthand for --dry-run")
	diff := flag.Bool("diff", false, "show unified diff of changes (implies --dry-run)")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: gomodrename [flags] <new-module-path>\n\nFlags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(1)
	}
	if *diff {
		*dryRun = true
	}
	useColor = *diff && isTerminal()
	if err := run(flag.Arg(0), *dryRun, *diff); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func isTerminal() bool {
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func run(newModPath string, dryRun, showDiff bool) error {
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
		ok, err := processFile(path, oldModPath, newModPath, dryRun, showDiff)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: skipping %s: %v\n", path, err)
			continue
		}
		if ok {
			changed = append(changed, path)
		}
	}

	// Show go.mod diff or update it.
	if showDiff {
		printGoModDiff(goModData, modFile, newModPath)
	} else if !dryRun {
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
func processFile(filePath, oldModPath, newModPath string, dryRun, showDiff bool) (bool, error) {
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
			if dryRun && !showDiff {
				line := fset.Position(imp.Path.Pos()).Line
				fmt.Printf("  %s:%d: %s -> %s\n", filePath, line, importPath, newPath)
			}
			imp.Path.Value = strconv.Quote(newPath)
			modified = true
		}
	}

	if !modified {
		return false, nil
	}

	if showDiff {
		original, err := os.ReadFile(filePath)
		if err != nil {
			return false, fmt.Errorf("reading file for diff: %w", err)
		}
		var buf bytes.Buffer
		if err := format.Node(&buf, fset, f); err != nil {
			return false, fmt.Errorf("formatting for diff: %w", err)
		}
		printUnifiedDiff(filePath, filePath, string(original), buf.String())
		return true, nil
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

func printGoModDiff(originalData []byte, f *modfile.File, newModPath string) {
	if err := f.AddModuleStmt(newModPath); err != nil {
		return
	}
	newData, err := f.Format()
	if err != nil {
		return
	}
	printUnifiedDiff("go.mod", "go.mod", string(originalData), string(newData))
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

// --- Unified diff implementation ---

func printUnifiedDiff(oldName, newName, oldText, newText string) {
	oldLines := splitLines(oldText)
	newLines := splitLines(newText)
	edits := diffLines(oldLines, newLines)
	hunks := buildHunks(edits, 3)
	if len(hunks) == 0 {
		return
	}
	colorPrintf(colorBold, "--- a/%s\n", oldName)
	colorPrintf(colorBold, "+++ b/%s\n", newName)
	for _, h := range hunks {
		colorPrintf(colorCyan, "@@ -%d,%d +%d,%d @@\n", h.oldStart, h.oldCount, h.newStart, h.newCount)
		for _, l := range h.lines {
			switch l.op {
			case '-':
				colorPrintf(colorRed, "-%s\n", l.text)
			case '+':
				colorPrintf(colorGreen, "+%s\n", l.text)
			default:
				fmt.Printf(" %s\n", l.text)
			}
		}
	}
}

func colorPrintf(color, format string, args ...any) {
	if useColor {
		fmt.Printf(color+format+colorReset, args...)
	} else {
		fmt.Printf(format, args...)
	}
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

type editLine struct {
	op   byte // ' ', '+', '-'
	text string
}

// diffLines computes an edit script between a and b using LCS.
func diffLines(a, b []string) []editLine {
	m, n := len(a), len(b)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	var result []editLine
	i, j := 0, 0
	for i < m && j < n {
		if a[i] == b[j] {
			result = append(result, editLine{' ', a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			result = append(result, editLine{'-', a[i]})
			i++
		} else {
			result = append(result, editLine{'+', b[j]})
			j++
		}
	}
	for ; i < m; i++ {
		result = append(result, editLine{'-', a[i]})
	}
	for ; j < n; j++ {
		result = append(result, editLine{'+', b[j]})
	}
	return result
}

type hunk struct {
	oldStart, oldCount int
	newStart, newCount int
	lines              []editLine
}

// buildHunks groups an edit script into unified diff hunks with the given context lines.
func buildHunks(edits []editLine, contextLines int) []hunk {
	var hunks []hunk
	i := 0
	for i < len(edits) {
		// Skip context-only lines.
		if edits[i].op == ' ' {
			i++
			continue
		}
		// Found a change — start a hunk.
		lo := i - contextLines
		if lo < 0 {
			lo = 0
		}
		// Extend hunk to include all nearby changes (within 2*context gap).
		end := i
		for end < len(edits) {
			if edits[end].op != ' ' {
				end++
				continue
			}
			// Count consecutive context lines.
			gap := 0
			for end+gap < len(edits) && edits[end+gap].op == ' ' {
				gap++
			}
			if gap < 2*contextLines+1 && end+gap < len(edits) {
				end += gap
			} else {
				break
			}
		}
		hi := end + contextLines
		if hi > len(edits) {
			hi = len(edits)
		}

		var h hunk
		oldLine, newLine := 1, 1
		// Count lines before the hunk start to get starting line numbers.
		for k := 0; k < lo; k++ {
			switch edits[k].op {
			case ' ':
				oldLine++
				newLine++
			case '-':
				oldLine++
			case '+':
				newLine++
			}
		}
		h.oldStart = oldLine
		h.newStart = newLine
		for k := lo; k < hi; k++ {
			h.lines = append(h.lines, edits[k])
			switch edits[k].op {
			case ' ':
				h.oldCount++
				h.newCount++
			case '-':
				h.oldCount++
			case '+':
				h.newCount++
			}
		}
		hunks = append(hunks, h)
		i = hi
	}
	return hunks
}

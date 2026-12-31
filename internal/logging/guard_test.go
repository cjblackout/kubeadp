// Copyright Contributors to the kubeadp project

package logging

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// The guard test keeps the logging rules enforceable in the source itself:
//
//   - no direct use of log/slog or klog: every line goes through one JSON
//     logger, this package;
//   - no logr verbosity of V(2) or higher: the zap backend would print it as
//     "Level(-2)" instead of a named level;
//   - every warn or error line written through logging.Log or logging.Fail
//     names the object it is about (kind, namespace, name). Request-scoped
//     helpers are exempt: their route field names the object;
//   - no logger.Error call with arguments and no fmt.Print/Printf/Println
//     (and no Fprint* to os.Stdout/os.Stderr) outside this package: a raw
//     error line bypasses the masking, the repetition control and the
//     object naming this package provides. err.Error() with zero arguments
//     stays legal; fmt.Fprint* to another writer (a cobra command's output,
//     an HTTP response) stays legal.
//
// Test files and the logging package itself are skipped. A new logger.Error
// or fmt.Print outside this package fails the test.

// moduleRoot walks up from this file to the directory that holds go.mod.
func moduleRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the guard test file")
	}
	dir := filepath.Dir(thisFile)
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("cannot find go.mod above the logging package")
	return ""
}

func guardTargets(t *testing.T) []string {
	root := moduleRoot(t)
	return []string{
		filepath.Join(root, "internal"),
		filepath.Join(root, "cmd"),
	}
}

func TestGuardNoSlogOrKlogImports(t *testing.T) {
	checkFiles(t, func(path string, file *ast.File) error {
		for _, imp := range file.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if p == "log/slog" || p == "log" {
				t.Errorf("%s: imports %q; log through the logging package instead", path, p)
			}
			if strings.HasPrefix(p, "k8s.io/klog") {
				t.Errorf("%s: imports %q; klog output is routed through the logging package, never imported", path, p)
			}
		}
		return nil
	})
}

func TestGuardNoVerbosityAboveDebug(t *testing.T) {
	checkFiles(t, func(path string, file *ast.File) error {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "V" || len(call.Args) != 1 {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.INT {
				return true
			}
			if n, err := strconv.Atoi(lit.Value); err == nil && n >= 2 {
				t.Errorf("%s: V(%d) would be printed as an unnamed level; use V(1) (debug), info, warn or error", path, n)
			}
			return true
		})
		return nil
	})
}

// isPackageNameIdent reports whether the expression is the plain identifier
// name (a package selector like http.Error).
func isPackageNameIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

// TestGuardNoDirectErrorLoggingAndStdoutPrinting bans logger.Error calls
// with arguments and fmt.Print/Printf/Println (and Fprint* to the process
// std streams) outside this package: such lines bypass the masking, the
// repetition control and the object naming. err.Error() with zero arguments
// is a method call, not logging, and stays legal; fmt.Fprint* to another
// writer stays legal.
func TestGuardNoDirectErrorLoggingAndStdoutPrinting(t *testing.T) {
	checkFiles(t, func(path string, file *ast.File) error {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				// X.Error(a, b...) with at least one argument: err.Error()
				// has none and stays legal, and http.Error writes an HTTP
				// answer, not a log line.
				if sel.Sel.Name == "Error" && len(call.Args) >= 1 && !isPackageNameIdent(sel.X, "http") {
					t.Errorf("%s: a logger.Error call outside internal/logging must go through the logging package (logging.Log, logging.Fail or a request helper)", path)
				}
				// fmt.Print, fmt.Println, fmt.Printf print to stdout
				// without the JSON logger.
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "fmt" {
					switch sel.Sel.Name {
					case "Print", "Printf", "Println":
						t.Errorf("%s: fmt.%s must go through the logging package (or write to a command's output writer)", path, sel.Sel.Name)
					case "Fprint", "Fprintf", "Fprintln":
						// Only a write to the process std streams is a log
						// line; other writers are answers, not logging.
						if len(call.Args) >= 1 {
							if id, ok := call.Args[0].(*ast.Ident); ok && (id.Name == "os.Stdout" || id.Name == "os.Stderr") {
								t.Errorf("%s: fmt.%s to the std streams must go through the logging package", path, sel.Sel.Name)
							}
							if sel, ok := call.Args[0].(*ast.SelectorExpr); ok {
								if id, ok := sel.X.(*ast.Ident); ok && id.Name == "os" && (sel.Sel.Name == "Stdout" || sel.Sel.Name == "Stderr") {
									t.Errorf("%s: fmt.%s to the std streams must go through the logging package", path, sel.Sel.Name)
								}
							}
						}
					}
				}
			}
			return true
		})
		return nil
	})
}

func TestGuardWarnAndErrorLinesNameTheObject(t *testing.T) {
	checkFiles(t, func(path string, file *ast.File) error {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "logging" {
				return true
			}
			var levelArgIdx int
			switch sel.Sel.Name {
			case "Log":
				// Log(logger, level, msg, err, fields...)
				levelArgIdx = 1
			case "Fail":
				// Fail(logger, level, key, msg, err, fields...)
				levelArgIdx = 1
			default:
				return true
			}
			if len(call.Args) <= levelArgIdx {
				return true
			}
			lvlSel, ok := call.Args[levelArgIdx].(*ast.SelectorExpr)
			if !ok {
				return true
			}
			lvlPkg, ok := lvlSel.X.(*ast.Ident)
			if !ok || lvlPkg.Name != "logging" {
				return true
			}
			if lvlSel.Sel.Name != "LevelError" && lvlSel.Sel.Name != "LevelWarn" {
				return true
			}
			for _, arg := range call.Args[levelArgIdx+1:] {
				// The Object field may also be nested, e.g. inside an
				// append(...) that extends a caller-provided field list.
				found := false
				ast.Inspect(arg, func(n ast.Node) bool {
					f, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					if fs, ok := f.Fun.(*ast.SelectorExpr); ok && fs.Sel.Name == "Object" {
						if fp, ok := fs.X.(*ast.Ident); ok && fp.Name == "logging" {
							found = true
							return false
						}
					}
					return true
				})
				if found {
					return true
				}
			}
			t.Errorf("%s: warn or error line through logging.%s without logging.Object; name the object (kind, namespace, name) the line is about", path, sel.Sel.Name)
			return true
		})
		return nil
	})
}

// checkFiles parses every non-test Go file below the module's internal and cmd
// directories (skipping the logging package itself) and runs check on each.
func checkFiles(t *testing.T, check func(path string, file *ast.File) error) {
	t.Helper()
	fset := token.NewFileSet()
	for _, dir := range guardTargets(t) {
		err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				if info.Name() == "vendor" || (info.Name() == "logging" && strings.HasSuffix(filepath.Dir(path), "internal")) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				t.Errorf("%s: parse: %v", path, perr)
				return nil
			}
			return check(path, file)
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
}

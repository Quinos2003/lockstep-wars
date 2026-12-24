// Package archtest enforces the hexagonal layout and the sim's determinism
// rules at build time.
package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/Quinos2003/lockstep-wars"

func repoRoot(t *testing.T) string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("no caller")
	}
	return filepath.Join(filepath.Dir(file), "..", "..")
}

type goFile struct {
	rel     string // path relative to repo root
	test    bool
	ast     *ast.File
	imports []string
}

func parseDir(t *testing.T, dir string) []goFile {
	root := repoRoot(t)
	var out []goFile
	fset := token.NewFileSet()
	if _, err := os.Stat(filepath.Join(root, dir)); os.IsNotExist(err) {
		t.Logf("%s does not exist yet", dir)
		return nil
	}
	err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			return err
		}
		full, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		gf := goFile{rel: filepath.ToSlash(rel), test: strings.HasSuffix(p, "_test.go"), ast: full}
		for _, imp := range f.Imports {
			v, _ := strconv.Unquote(imp.Path.Value)
			gf.imports = append(gf.imports, v)
		}
		out = append(out, gf)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Logf("no go files under %s yet", dir)
	}
	return out
}

func isStdlib(path string) bool {
	first := strings.SplitN(path, "/", 2)[0]
	return !strings.Contains(first, ".")
}

// infra packages the core must never touch: networking, OS, JS bridge,
// unsafe memory, databases.
var infraPrefixes = []string{"net", "os", "syscall", "unsafe", "database", "plugin", "crypto/tls"}

func isInfra(path string) bool {
	for _, p := range infraPrefixes {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func TestCoreImportsNoInfra(t *testing.T) {
	for _, f := range parseDir(t, "internal/core") {
		for _, imp := range f.imports {
			switch {
			case strings.HasPrefix(imp, module+"/internal/core/"):
			case strings.HasPrefix(imp, module):
				t.Errorf("%s: core imports outside core: %s", f.rel, imp)
			case !isStdlib(imp):
				t.Errorf("%s: core imports third-party package %s", f.rel, imp)
			case isInfra(imp):
				t.Errorf("%s: core imports infra package %s", f.rel, imp)
			}
		}
	}
}

func TestDomainDoesNotImportServicesOrPorts(t *testing.T) {
	for _, f := range parseDir(t, "internal/core/domain") {
		for _, imp := range f.imports {
			if strings.HasPrefix(imp, module+"/internal/core/service") || strings.HasPrefix(imp, module+"/internal/core/ports") {
				t.Errorf("%s: domain imports %s", f.rel, imp)
			}
		}
	}
}

func TestAdaptersDoNotImportCmd(t *testing.T) {
	for _, f := range parseDir(t, "internal/adapters") {
		for _, imp := range f.imports {
			if strings.HasPrefix(imp, module+"/cmd") {
				t.Errorf("%s: adapter imports %s", f.rel, imp)
			}
		}
	}
}

// The simulation must be bit-identical on every platform, so production
// code in the core may not use floats, the float math package, wall-clock
// time or Go's randomised map-friendly helpers.
var nondeterministicImports = map[string]bool{
	"math":      true,
	"math/rand": true,
	"math/big":  true,
	"time":      true,
	"maps":      true,
}

func TestCoreHasNoFloatsOrNondeterministicImports(t *testing.T) {
	for _, f := range parseDir(t, "internal/core") {
		if f.test {
			continue
		}
		for _, imp := range f.imports {
			if nondeterministicImports[imp] || strings.HasPrefix(imp, "math/rand/") {
				t.Errorf("%s: imports %s", f.rel, imp)
			}
		}
		ast.Inspect(f.ast, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.Ident:
				if x.Name == "float32" || x.Name == "float64" || x.Name == "complex64" || x.Name == "complex128" {
					t.Errorf("%s: uses %s", f.rel, x.Name)
				}
			case *ast.BasicLit:
				if x.Kind == token.FLOAT || x.Kind == token.IMAG {
					t.Errorf("%s: float literal %s", f.rel, x.Value)
				}
			}
			return true
		})
	}
}

// Ranging over a Go map has random order. The sim domain must not do it.
func TestSimDoesNotRangeOverMaps(t *testing.T) {
	for _, f := range parseDir(t, "internal/core/domain") {
		if f.test {
			continue
		}
		mapVars := map[string]bool{}
		ast.Inspect(f.ast, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.ValueSpec:
				if _, ok := x.Type.(*ast.MapType); ok {
					for _, name := range x.Names {
						mapVars[name.Name] = true
					}
				}
			case *ast.Field:
				if _, ok := x.Type.(*ast.MapType); ok {
					for _, name := range x.Names {
						mapVars[name.Name] = true
					}
				}
			case *ast.CompositeLit:
				if _, ok := x.Type.(*ast.MapType); ok {
					t.Errorf("%s: map literal in domain; use sorted slices", f.rel)
				}
			case *ast.CallExpr:
				if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "make" && len(x.Args) > 0 {
					if _, ok := x.Args[0].(*ast.MapType); ok {
						t.Errorf("%s: make(map) in domain; use sorted slices", f.rel)
					}
				}
			case *ast.RangeStmt:
				if id, ok := x.X.(*ast.Ident); ok && mapVars[id.Name] {
					t.Errorf("%s: range over map %s", f.rel, id.Name)
				}
			}
			return true
		})
	}
}

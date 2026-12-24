// Package archtest enforces the hexagonal layout and the simulation's
// determinism rules. The checker works on any directory tree so it can be
// tested against synthetic violations as well as run on this module.
package archtest

import (
	"bufio"
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Violation is one broken rule.
type Violation struct {
	File string
	Msg  string
}

func (v Violation) String() string { return v.File + ": " + v.Msg }

// skipDir reports whether a directory is outside the checked code. vendor,
// node_modules and client are skipped only at the module root; testdata
// and hidden or underscore directories are skipped anywhere.
func skipDir(rel string, name string) bool {
	if rel != "." && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata") {
		return true
	}
	switch rel {
	case "vendor", "node_modules", "client":
		return true
	}
	return false
}

// infra packages the core must never import: networking, OS, the JS
// bridge, unsafe memory, databases, wall-clock time.
var infraPrefixes = []string{"net", "os", "syscall", "unsafe", "database", "plugin", "crypto/tls", "time"}

func hasPathPrefix(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func isInfra(path string) bool {
	for _, p := range infraPrefixes {
		if hasPathPrefix(path, p) {
			return true
		}
	}
	return false
}

func isStdlib(path string) bool {
	return !strings.Contains(strings.SplitN(path, "/", 2)[0], ".")
}

// Imports that can bring floats or non-deterministic iteration into the
// core. "math" is special-cased: only integer constants may be used.
var bannedCoreImports = []string{"math/rand", "math/big", "math/cmplx", "maps"}

var mathIntConsts = map[string]bool{
	"MaxInt": true, "MinInt": true, "MaxInt8": true, "MinInt8": true, "MaxInt16": true, "MinInt16": true,
	"MaxInt32": true, "MinInt32": true, "MaxInt64": true, "MinInt64": true,
	"MaxUint": true, "MaxUint8": true, "MaxUint16": true, "MaxUint32": true, "MaxUint64": true,
}

type file struct {
	rel  string
	test bool
	ast  *ast.File
}

func load(root string) ([]file, []Violation) {
	var out []file
	var bad []Violation
	fset := token.NewFileSet()
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			bad = append(bad, Violation{p, err.Error()})
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if skipDir(rel, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			bad = append(bad, Violation{rel, "parse: " + err.Error()})
			return nil
		}
		out = append(out, file{rel: rel, test: strings.HasSuffix(p, "_test.go"), ast: f})
		return nil
	})
	return out, bad
}

// Check applies every static rule to the module rooted at root.
func Check(root, module string) []Violation {
	files, out := load(root)
	add := func(f file, msg string) { out = append(out, Violation{f.rel, msg}) }
	for _, f := range files {
		core := strings.HasPrefix(f.rel, "internal/core/")
		domain := strings.HasPrefix(f.rel, "internal/core/domain/")
		inCmd := strings.HasPrefix(f.rel, "cmd/")
		for _, imp := range f.ast.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if !inCmd && hasPathPrefix(path, module+"/cmd") {
				add(f, "imports composition root "+path)
			}
			if !core {
				continue
			}
			if imp.Name != nil && imp.Name.Name == "." {
				add(f, "dot import of "+path)
			}
			switch {
			case strings.HasPrefix(path, module+"/internal/core/"):
				if domain && (hasPathPrefix(path, module+"/internal/core/service") || hasPathPrefix(path, module+"/internal/core/ports")) {
					add(f, "domain imports "+path)
				}
			case hasPathPrefix(path, module):
				add(f, "core imports outside core: "+path)
			case !isStdlib(path):
				add(f, "core imports third-party package "+path)
			case isInfra(path) && !f.test:
				add(f, "core imports infra package "+path)
			}
			if !f.test {
				for _, b := range bannedCoreImports {
					if hasPathPrefix(path, b) {
						add(f, "core imports "+path)
					}
				}
			}
		}
		if core && !f.test {
			checkDeterminism(f, add)
		}
		if domain && !f.test {
			checkDomain(f, add)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// checkDeterminism bans floats in all their forms.
func checkDeterminism(f file, add func(file, string)) {
	mathName := ""
	for _, imp := range f.ast.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == "math" {
			mathName = "math"
			if imp.Name != nil {
				mathName = imp.Name.Name
			}
		}
	}
	ast.Inspect(f.ast, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			switch x.Name {
			case "float32", "float64", "complex64", "complex128", "complex", "real", "imag":
				add(f, "uses "+x.Name)
			}
		case *ast.BasicLit:
			if x.Kind == token.FLOAT || x.Kind == token.IMAG {
				add(f, "float literal "+x.Value)
			}
		case *ast.SelectorExpr:
			if strings.Contains(x.Sel.Name, "Float") {
				add(f, "calls float API "+x.Sel.Name)
			}
			if id, ok := x.X.(*ast.Ident); ok && mathName != "" && id.Name == mathName && !mathIntConsts[x.Sel.Name] {
				add(f, "uses math."+x.Sel.Name+" (only integer constants allowed)")
			}
		}
		return true
	})
}

// checkDomain bans concurrency and map iteration inside the simulation.
func checkDomain(f file, add func(file, string)) {
	mapVars := map[string]bool{}
	ast.Inspect(f.ast, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.GoStmt:
			add(f, "go statement in domain")
		case *ast.SelectStmt:
			add(f, "select statement in domain")
		case *ast.ChanType:
			add(f, "channel type in domain")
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
				add(f, "map literal in domain; use sorted slices")
			}
		case *ast.CallExpr:
			if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "make" && len(x.Args) > 0 {
				if _, ok := x.Args[0].(*ast.MapType); ok {
					add(f, "make(map) in domain; use sorted slices")
				}
			}
		case *ast.RangeStmt:
			if id, ok := x.X.(*ast.Ident); ok && mapVars[id.Name] {
				add(f, "range over map "+id.Name)
			}
		}
		return true
	})
}

// CheckDeps runs `go list -deps` on the core and rejects any transitive
// dependency on infra packages, third-party modules or adapters.
func CheckDeps(root, module string) ([]Violation, error) {
	cmd := exec.Command("go", "list", "-deps", "./internal/core/...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, &listError{err: err, stderr: stderr.String()}
	}
	var bad []Violation
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		p := sc.Text()
		switch {
		case strings.HasPrefix(p, module+"/internal/core/"):
		case hasPathPrefix(p, module):
			bad = append(bad, Violation{"go list -deps", "core depends on " + p})
		case !isStdlib(p):
			bad = append(bad, Violation{"go list -deps", "core depends on third-party " + p})
		case isTransitiveInfra(p):
			bad = append(bad, Violation{"go list -deps", "core depends on infra " + p})
		}
	}
	return bad, nil
}

// unsafe is allowed transitively (the runtime uses it); everything else in
// the infra list is not.
func isTransitiveInfra(p string) bool {
	return isInfra(p) && !hasPathPrefix(p, "unsafe")
}

type listError struct {
	err    error
	stderr string
}

func (e *listError) Error() string { return "go list: " + e.err.Error() + ": " + e.stderr }

package archtest

import (
	"os"
	"path/filepath"
	"runtime"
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

func TestModuleFollowsRules(t *testing.T) {
	for _, v := range Check(repoRoot(t), module) {
		t.Error(v)
	}
}

func TestCoreTransitiveDeps(t *testing.T) {
	bad, err := CheckDeps(repoRoot(t), module)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range bad {
		t.Error(v)
	}
}

// The checker is only worth something if it catches violations, so it is
// run against a synthetic module with one violation per rule.
func TestCheckerCatchesViolations(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const m = "example.com/x"
	write("go.mod", "module example.com/x\n\ngo 1.26\n")
	cases := map[string]struct{ rel, src, want string }{
		"float ident":     {"internal/core/domain/a/a.go", "package a\nvar x float64\n", "uses float64"},
		"float literal":   {"internal/core/domain/b/b.go", "package b\nvar x = 1.5\n", "float literal 1.5"},
		"math func":       {"internal/core/domain/c/c.go", "package c\nimport \"math\"\nvar x = math.Sqrt\n", "uses math.Sqrt"},
		"math alias":      {"internal/core/domain/c2/c.go", "package c\nimport m \"math\"\nvar x = m.Floor\n", "uses math.Floor"},
		"float api":       {"internal/core/service/d/d.go", "package d\nimport \"strconv\"\nvar x = strconv.FormatFloat\n", "calls float API FormatFloat"},
		"dot import":      {"internal/core/service/e/e.go", "package e\nimport . \"strings\"\nvar x = ToUpper\n", "dot import of strings"},
		"infra import":    {"internal/core/service/f/f.go", "package f\nimport _ \"net/http\"\n", "core imports infra package net/http"},
		"time import":     {"internal/core/domain/g/g.go", "package g\nimport _ \"time\"\n", "core imports infra package time"},
		"third party":     {"internal/core/ports/h/h.go", "package h\nimport _ \"github.com/a/b\"\n", "core imports third-party package github.com/a/b"},
		"adapter import":  {"internal/core/service/i/i.go", "package i\nimport _ \"example.com/x/internal/adapters/z\"\n", "core imports outside core"},
		"domain->service": {"internal/core/domain/j/j.go", "package j\nimport _ \"example.com/x/internal/core/service/s\"\n", "domain imports example.com/x/internal/core/service/s"},
		"rand import":     {"internal/core/domain/k/k.go", "package k\nimport _ \"math/rand/v2\"\n", "core imports math/rand/v2"},
		"maps import":     {"internal/core/domain/l/l.go", "package l\nimport _ \"maps\"\n", "core imports maps"},
		"go stmt":         {"internal/core/domain/n/n.go", "package n\nfunc f() { go f() }\n", "go statement in domain"},
		"select":          {"internal/core/domain/o/o.go", "package o\nfunc f() { select {} }\n", "select statement in domain"},
		"chan":            {"internal/core/domain/p/p.go", "package p\nvar c chan int\n", "channel type in domain"},
		"make map":        {"internal/core/domain/q/q.go", "package q\nvar m = make(map[int]int)\n", "map type in domain"},
		"map literal":     {"internal/core/domain/r/r.go", "package r\nvar m = map[int]int{}\n", "map type in domain"},
		"range map":       {"internal/core/domain/s/s.go", "package s\nfunc f(m map[int]int) { for range m {} }\n", "map type in domain"},
		"field map":       {"internal/core/domain/s2/s.go", "package s\ntype W struct{ m map[int]int }\nfunc (w W) f() { for range w.m {} }\n", "map type in domain"},
		"named map":       {"internal/core/domain/s3/s.go", "package s\ntype M map[int]int\n", "map type in domain"},
		"returned map":    {"internal/core/domain/s4/s.go", "package s\nfunc g() (m map[int]int) { return }\n", "map type in domain"},
		"crypto rand":     {"internal/core/domain/v/v.go", "package v\nimport _ \"crypto/rand\"\n", "core imports crypto/rand"},
		"runtime":         {"internal/core/domain/w/w.go", "package w\nimport _ \"runtime\"\n", "core imports runtime"},
		"maphash":         {"internal/core/domain/y/y.go", "package y\nimport _ \"hash/maphash\"\n", "core imports hash/maphash"},
		"cmd import":      {"internal/adapters/t/t.go", "package t\nimport _ \"example.com/x/cmd/relay\"\n", "imports composition root"},
		"complex builtin": {"internal/core/domain/u/u.go", "package u\nvar x = real(1)\n", "uses real"},
	}
	for _, c := range cases {
		write(c.rel, c.src)
	}
	// allowed: integer math constants, tests, skipped dirs
	write("internal/core/domain/ok/ok.go", "package ok\nimport \"math\"\nconst x = math.MaxInt32\n")
	write("internal/core/domain/ok/ok_test.go", "package ok\nvar f = 1.5\n")
	write("internal/core/domain/testdata/td.go", "package td\nvar f = 1.5\n")
	write("internal/core/domain/.hidden/h.go", "package h\nvar f = 1.5\n")
	write("client/c.go", "package c\nimport _ \"example.com/x/cmd/relay\"\n")
	write("internal/client/c.go", "package c\nimport _ \"example.com/x/cmd/relay\"\n") // client skipped only at root

	got := Check(root, m)
	joined := ""
	for _, v := range got {
		joined += v.String() + "\n"
	}
	for name, c := range cases {
		if !strings.Contains(joined, c.rel+": "+c.want) {
			t.Errorf("%s: no violation %q for %s", name, c.want, c.rel)
		}
	}
	for _, clean := range []string{"domain/ok/", "testdata", ".hidden", "client/c.go: "} {
		for _, v := range got {
			if strings.Contains(v.String(), clean) && !strings.HasPrefix(v.File, "internal/client") {
				t.Errorf("unexpected violation %s", v)
			}
		}
	}
	if !strings.Contains(joined, "internal/client/c.go: imports composition root") {
		t.Error("nested client dir must not be skipped")
	}
}

// TestCheckDepsAllowsFmtAndContext: ports and services take context and
// format errors; those pull in os, syscall and time, which must not count
// against the core. Networking still does, even indirectly.
func TestCheckDepsAllowsFmtAndContext(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/x\n\ngo 1.26\n")
	write("internal/core/ports/p.go", "package p\nimport (\n\t\"context\"\n\t\"fmt\"\n)\nvar _ = fmt.Sprint\nvar _ context.Context\n")
	bad, err := CheckDeps(root, "example.com/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) != 0 {
		t.Fatalf("fmt and context flagged: %v", bad)
	}
	write("internal/core/service/s.go", "package s\nimport _ \"net/http\"\n")
	bad, err = CheckDeps(root, "example.com/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) == 0 {
		t.Fatal("net/http under the core not flagged")
	}
}

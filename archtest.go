// Package archtest checks which packages an application's packages import, so
// a test fails when code crosses an architectural boundary:
//
//	func TestArchitecture(t *testing.T) {
//		archtest.Package(t, "app/orders/...").
//			MustNotImport("app/handlers/...", "app/routes")
//	}
//
// Patterns are import paths, and a trailing /... also matches every package
// below the path, as it does for the go command.
package archtest

import (
	"bufio"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Packages are the packages of the module under test that a pattern matches.
type Packages struct {
	t       testing.TB
	pattern string
	module  *module
}

// Package selects the packages that pattern matches in the module that holds
// the running test. The test fails if there are none, so a renamed package
// can't leave a rule that checks nothing.
func Package(t testing.TB, pattern string) *Packages {
	t.Helper()

	m, err := load()
	if err != nil {
		t.Fatalf("archtest: %v", err)
	}
	if err := m.check(pattern); err != nil {
		t.Fatalf("archtest: %v", err)
	}
	if !m.has(pattern) {
		t.Fatalf("archtest: no package matches %s", pattern)
	}

	return &Packages{t: t, pattern: pattern, module: m}
}

// MustNotImport fails the test for each import of a package that one of
// patterns matches. It checks direct imports in every file except _test.go
// files and those marked //go:build ignore, whatever the file's other build
// constraints. The selected packages may always import each other.
//
// A pattern inside the module must match a package, for the same reason that
// Package's must.
func (p *Packages) MustNotImport(patterns ...string) *Packages {
	p.t.Helper()

	if len(patterns) == 0 {
		p.t.Errorf("archtest: MustNotImport needs at least one pattern")
	}
	for _, pattern := range patterns {
		if err := p.module.check(pattern); err != nil {
			p.t.Errorf("archtest: %v", err)
		}
	}

	for _, imp := range p.module.imports {
		if !matches(p.pattern, imp.from) || matches(p.pattern, imp.to) {
			continue
		}
		for _, pattern := range patterns {
			if matches(pattern, imp.to) {
				p.t.Errorf("%s:%d: %s must not import %s", imp.file, imp.line, imp.from, imp.to)
				break
			}
		}
	}

	return p
}

type module struct {
	path     string
	packages map[string]bool
	imports  []imported
}

type imported struct {
	from, to string
	file     string // relative to the module's root
	line     int
}

func (m *module) has(pattern string) bool {
	for pkg := range m.packages {
		if matches(pattern, pkg) {
			return true
		}
	}

	return false
}

// check returns an error for a pattern that can't match what its author meant,
// which would otherwise leave a rule that always passes.
func (m *module) check(pattern string) error {
	name := strings.TrimSuffix(pattern, "/...")
	if pattern == "" {
		return errors.New("the pattern is empty")
	}
	if name == "" || strings.Contains(name, "...") {
		return fmt.Errorf("%s may only have ... at its end, after a slash", pattern)
	}
	if matches(m.path+"/...", name) {
		if !m.has(pattern) {
			return fmt.Errorf("no package matches %s", pattern)
		}
		return nil
	}

	relative := name[0] == '.' || name[0] == '/'
	full := path.Join(m.path, pattern)
	if m.has(full) && (relative || !standard(name)) {
		return fmt.Errorf("%s is not an import path: use %s", pattern, full)
	}
	if relative {
		return fmt.Errorf("%s is not an import path", pattern)
	}

	return nil
}

// standard reports whether the standard library has a directory at name. It
// reports true if it can't tell, since a rule may name a standard package that
// shares its name with one of the module's, such as log and app/log.
func standard(name string) bool {
	src := filepath.Join(build.Default.GOROOT, "src")
	if _, err := os.Stat(src); err != nil {
		return true
	}
	_, err := os.Stat(filepath.Join(src, filepath.FromSlash(name)))

	return err == nil
}

// load reads the imports of the module that holds the working directory,
// which go test sets to the test's package. It reads the files itself rather
// than running go list, so go test sees them and reruns a cached test when
// they change.
func load() (*module, error) {
	root, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	for !isFile(filepath.Join(root, "go.mod")) {
		parent := filepath.Dir(root)
		if parent == root {
			return nil, errors.New("no go.mod in the test's directory or its parents")
		}
		root = parent
	}

	m := &module{packages: map[string]bool{}}
	if m.path, err = modulePath(filepath.Join(root, "go.mod")); err != nil {
		return nil, err
	}

	err = filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		base := entry.Name()
		if entry.IsDir() {
			if name != root && (skipped(base) || isFile(filepath.Join(name, "go.mod"))) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(base, ".go") || strings.HasSuffix(base, "_test.go") || base[0] == '.' || base[0] == '_' {
			return nil
		}

		return m.read(root, name)
	})

	return m, err
}

func (m *module) read(root, name string) error {
	rel, err := filepath.Rel(root, name)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	from := path.Join(m.path, path.Dir(rel))

	files := token.NewFileSet()
	file, err := parser.ParseFile(files, name, nil, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		return err
	}
	if ignored(file) {
		return nil
	}

	m.packages[from] = true
	for _, spec := range file.Imports {
		to, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return err
		}
		m.imports = append(m.imports, imported{from, to, rel, files.Position(spec.Pos()).Line})
	}

	return nil
}

// ignored reports whether file is marked //go:build ignore, as a script that
// is kept beside a package without being part of it.
func ignored(file *ast.File) bool {
	for _, group := range file.Comments {
		if group.Pos() > file.Package {
			break
		}
		for _, comment := range group.List {
			if expr, err := constraint.Parse(comment.Text); err == nil && expr.String() == "ignore" {
				return true
			}
		}
	}

	return false
}

// skipped reports whether the go command ignores directories with this name,
// or, for node_modules, whether Laravel's go.mod tells it to.
func skipped(dir string) bool {
	return dir[0] == '.' || dir[0] == '_' || dir == "testdata" || dir == "vendor" || dir == "node_modules"
}

func isFile(name string) bool {
	info, err := os.Stat(name)
	return err == nil && !info.IsDir()
}

func modulePath(name string) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()

	lines := bufio.NewScanner(file)
	for lines.Scan() {
		if fields := strings.Fields(lines.Text()); len(fields) > 1 && fields[0] == "module" {
			return strings.Trim(fields[1], "\"`"), nil
		}
	}
	if err := lines.Err(); err != nil {
		return "", err
	}

	return "", fmt.Errorf("%s declares no module", name)
}

func matches(pattern, pkg string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "/..."); ok {
		return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
	}

	return pkg == pattern
}

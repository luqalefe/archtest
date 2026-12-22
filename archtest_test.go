package archtest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/luqalefe/archtest"
)

// recorder is a testing.TB that keeps the failures reported to it.
type recorder struct {
	testing.TB
	failures []string
}

func (r *recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.Errorf(format, args...)
	runtime.Goexit()
}

// check runs rule from a package inside a module that holds files, and
// returns its failures.
func check(t *testing.T, files map[string]string, rule func(t testing.TB)) []string {
	t.Helper()
	root := t.TempDir()
	files["go.mod"] = "module app // the app\n\ngo 1.27\n"
	files["tests/arch/arch.go"] = "package arch\n"
	for name, contents := range files {
		name = filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(filepath.Join(root, "tests", "arch"))

	r := &recorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		rule(r)
	}()
	<-done

	return r.failures
}

func TestMustNotImport(t *testing.T) {
	const handlers = "package handlers\n"
	tests := map[string]struct {
		files map[string]string
		from  string
		not   []string
		want  []string
	}{
		"allowed import": {
			files: map[string]string{"orders/a.go": "package orders\nimport \"app/models\"\n", "models/a.go": "package models\n", "handlers/a.go": handlers},
			from:  "app/orders/...", not: []string{"app/handlers/..."},
		},
		"forbidden import": {
			files: map[string]string{"orders/a.go": "package orders\n\nimport (\n\t\"fmt\"\n\n\th \"app/handlers/web\"\n)\n", "handlers/web/a.go": "package web\n"},
			from:  "app/orders/...", not: []string{"app/handlers/..."},
			want: []string{"orders/a.go:6: app/orders must not import app/handlers/web"},
		},
		"one failure when two patterns match": {
			files: map[string]string{"orders/a.go": "package orders\nimport \"app/handlers\"\n", "handlers/a.go": handlers},
			from:  "app/orders", not: []string{"app/handlers", "app/handlers/..."},
			want: []string{"orders/a.go:2: app/orders must not import app/handlers"},
		},
		"packages outside the module": {
			files: map[string]string{"orders/a.go": "package orders\nimport \"go.laravel.com/web\"\n"},
			from:  "app/orders/...", not: []string{"go.laravel.com/web/...", "net/http"},
			want: []string{"orders/a.go:2: app/orders must not import go.laravel.com/web"},
		},
		"subpackage only matches with dots": {
			files: map[string]string{"orders/tax/a.go": "package tax\nimport \"app/handlers\"\n", "orders/a.go": "package orders\n", "handlers/a.go": handlers},
			from:  "app/orders", not: []string{"app/handlers"},
		},
		"similar prefix": {
			files: map[string]string{"orders/a.go": "package orders\nimport \"app/handlersx\"\n", "handlersx/a.go": "package handlersx\n", "handlers/a.go": handlers},
			from:  "app/orders/...", not: []string{"app/handlers/..."},
		},
		"selected packages import each other": {
			files: map[string]string{"orders/a.go": "package orders\nimport \"app/orders/tax\"\n", "orders/tax/a.go": "package tax\n"},
			from:  "app/orders/...", not: []string{"app/..."},
		},
		"ignored files": {
			files: map[string]string{
				"orders/a.go": "package orders\n", "handlers/a.go": handlers,
				"orders/a_test.go":         "package orders\nimport \"app/handlers\"\n",
				"orders/testdata/a.go":     "package x\nimport \"app/handlers\"\n",
				"orders/nested/go.mod":     "module nested\n",
				"orders/nested/a.go":       "package nested\nimport \"app/handlers\"\n",
				"node_modules/x/broken.go": "not go",
				"vendor/x/broken.go":       "not go",
				".cache/broken.go":         "not go",
				"_old/broken.go":           "not go",
				"orders/_draft.go":         "not go",
				"orders/.#a.go":            "not go",
			},
			from: "app/orders/...", not: []string{"app/handlers"},
		},
		"build constraints don't hide an import": {
			files: map[string]string{"orders/a_plan9.go": "//go:build never\n\npackage orders\nimport \"app/handlers\"\n", "handlers/a.go": handlers},
			from:  "app/orders", not: []string{"app/handlers"},
			want: []string{"orders/a_plan9.go:4: app/orders must not import app/handlers"},
		},
		"relative forbidden pattern": {
			files: map[string]string{"orders/a.go": "package orders\nimport \"app/handlers\"\n", "handlers/a.go": handlers}, from: "app/orders", not: []string{"./handlers/..."},
			want: []string{"archtest: ./handlers/... is not an import path: use app/handlers/..."},
		},
		"forbidden pattern without the module's path": {
			files: map[string]string{"orders/a.go": "package orders\nimport \"app/handlers\"\n", "handlers/a.go": handlers}, from: "app/orders", not: []string{"handlers/..."},
			want: []string{"archtest: handlers/... is not an import path: use app/handlers/..."},
		},
		"unknown relative pattern": {
			files: map[string]string{"orders/a.go": "package orders\n"}, from: "app/orders", not: []string{"./nope"},
			want: []string{"archtest: ./nope is not an import path"},
		},
		"standard package that shares a name with the module's": {
			files: map[string]string{"orders/a.go": "package orders\nimport \"log\"\n", "log/a.go": "package log\n"}, from: "app/orders", not: []string{"log"},
			want: []string{"orders/a.go:2: app/orders must not import log"},
		},
		"selected package without the module's path": {
			files: map[string]string{"orders/a.go": "package orders\n"}, from: "orders/...", not: []string{"net/http"},
			want: []string{"archtest: orders/... is not an import path: use app/orders/..."},
		},
		"empty pattern": {
			files: map[string]string{"orders/a.go": "package orders\n"}, from: "app/orders", not: []string{""},
			want: []string{"archtest: the pattern is empty"},
		},
		"scripts marked ignore": {
			files: map[string]string{"orders/a.go": "package orders\n", "orders/gen.go": "// Copyright\n\n//go:build ignore\n\npackage main\nimport \"net/http\"\n"}, from: "app/orders", not: []string{"net/http"},
		},
		"no forbidden patterns": {
			files: map[string]string{"orders/a.go": "package orders\n"}, from: "app/orders",
			want: []string{"archtest: MustNotImport needs at least one pattern"},
		},
		"dots in the middle": {
			files: map[string]string{"orders/a.go": "package orders\nimport \"example.com/x/http\"\n"}, from: "app/orders", not: []string{"example.com/.../http"},
			want: []string{"archtest: example.com/.../http may only have ... at its end, after a slash"},
		},
		"unknown selected package": {
			files: map[string]string{}, from: "app/order/...", not: []string{"net/http"},
			want: []string{"archtest: no package matches app/order/..."},
		},
		"unknown forbidden package": {
			files: map[string]string{"orders/a.go": "package orders\n"}, from: "app/orders", not: []string{"app/handler/..."},
			want: []string{"archtest: no package matches app/handler/..."},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			got := check(t, test.files, func(t testing.TB) {
				archtest.Package(t, test.from).MustNotImport(test.not...)
			})
			if !slices.Equal(got, test.want) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

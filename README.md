# archtest

Architecture tests for Go applications: a test fails when a package imports something it shouldn't.

This is a prototype for a [Laravel Go](https://github.com/laravel/go-framework) feature proposal. It uses only the standard library and works in any Go module.

```go
func TestOrdersDontDependOnHTTP(t *testing.T) {
	archtest.Package(t, "app/orders/...").
		MustNotImport("app/handlers/...", "go.laravel.com/web")
}
```

```text
orders/receipt.go:3: app/orders must not import app/handlers/invoices
```

## Behavior

- A trailing `/...` also matches every package below the path, as it does for the `go` command.
- Only direct imports are checked. `_test.go` files are ignored.
- Files are checked whatever their build constraints, except scripts marked `//go:build ignore`.
- The selected packages may always import each other.
- A pattern that matches no package in your module fails the test, and so does one that leaves out the module's path (`handlers/...` for `app/handlers/...`). A typo or a renamed package can't leave a rule that checks nothing. Packages outside your module can't be verified this way.
- `go test` caching works: changing an import reruns the test.

Requires Go 1.27 or later.

## License

MIT

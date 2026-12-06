package logerr

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// logMethods are the slog.Logger methods that write a line or carry
// attributes into one.
var logMethods = map[string]bool{
	"Debug": true, "Info": true, "Warn": true, "Error": true,
	"DebugContext": true, "InfoContext": true, "WarnContext": true, "ErrorContext": true,
	"Log": true, "LogAttrs": true, "With": true,
}

// stdLog are the standard log package's functions, which write to the same
// stderr as the JSON log.
var stdLog = map[string]bool{
	"Fatal": true, "Fatalf": true, "Fatalln": true, "Print": true, "Printf": true, "Println": true,
	"Panic": true, "Panicf": true, "Panicln": true,
}

// attrFuncs are slog's attribute constructors that take a value.
var attrFuncs = map[string]bool{"String": true, "Any": true, "Group": true}

// maskers are functions outside this package that build a log line's
// attributes from an error with this package; their own bodies are checked
// like any other code.
var maskers = map[string]bool{
	"errAttrs": true, // internal/planque: the error, and a connector's reason
}

// errName says an identifier reads as an error: err, or one ending in err
// or Err (gerr, saveErr).
func errName(s string) bool {
	return s == "err" || strings.HasSuffix(s, "err") || strings.HasSuffix(s, "Err")
}

// logCall says call writes a log line or builds one's attribute: a method
// named as a slog.Logger's that writes (x.WarnContext(…), x.Error("…", …),
// never the zero-argument err.Error()), slog.String, slog.Any, slog.Group, or
// the standard log package's Fatal, Print and Panic.
func logCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "slog" {
		return attrFuncs[sel.Sel.Name]
	} else if ok && pkg.Name == "log" {
		return stdLog[sel.Sel.Name]
	} else if ok && pkg.Name == "http" {
		return false // http.Error answers a request; it writes no log line
	}
	return logMethods[sel.Sel.Name] && len(call.Args) > 0
}

// maskedCall says call masks what it's given: this package's, or a masker.
func maskedCall(call *ast.CallExpr) bool {
	switch f := call.Fun.(type) {
	case *ast.SelectorExpr:
		pkg, ok := f.X.(*ast.Ident)
		return ok && pkg.Name == "logerr"
	case *ast.Ident:
		return maskers[f.Name]
	}
	return false
}

// unmasked is each place in f where an error reaches a log call or a slog
// attribute other than through a masker: x.Error(), or an error itself
// (err, gerr, g.saveErr), which slog writes as its Error().
func unmasked(fset *token.FileSet, f *ast.File) []string {
	var found []string
	seen := map[token.Pos]bool{}
	flag := func(pos token.Pos, what string) {
		if !seen[pos] {
			seen[pos] = true
			found = append(found, fset.Position(pos).String()+": "+what)
		}
	}
	var walk func(n ast.Node) bool
	walk = func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if maskedCall(x) {
				return false
			}
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Error" && len(x.Args) == 0 {
				flag(x.Pos(), exprText(sel.X)+".Error()")
				return false
			}
		case *ast.SelectorExpr:
			// A field named as an error (g.saveErr) is one too; what it's
			// read from is walked on its own, so a package's name isn't read
			// as a field.
			if errName(x.Sel.Name) {
				flag(x.Pos(), exprText(x))
			}
			ast.Inspect(x.X, walk)
			return false
		case *ast.Ident:
			if errName(x.Name) {
				flag(x.Pos(), x.Name)
			}
		}
		return true
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && logCall(call) {
			for _, arg := range call.Args {
				ast.Inspect(arg, walk)
			}
		}
		return true
	})
	return found
}

func exprText(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return exprText(x.X) + "." + x.Sel.Name
	}
	return "…"
}

// Invariant: no log line carries an error's text unmasked. In every log call,
// slog attribute and standard log call under internal/ and cmd/, an error
// reaches the line only
// through this package (Err, Attr, Text, Mask) or a masker.
func TestNoRawErrorInALogLine(t *testing.T) {
	fset := token.NewFileSet()
	var found []string
	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				// The fakes stand in for vendors in tests; this package masks.
				if d.Name() == "testdata" || path == "../../internal/fakes" || path == "../../internal/logerr" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			found = append(found, unmasked(fset, f)...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range found {
		t.Errorf("%s: an error in a log line unmasked; pass it through logerr.Err, logerr.Attr or logerr.Text", f)
	}
}

// The guard finds each shape an error reaches a log line in, and passes the
// masked ones and what isn't a log line.
func TestTheGuardFindsEachShape(t *testing.T) {
	src := `package p

func f() {
	l.WarnContext(ctx, "a", slog.String("err", err.Error()))
	l.Warn("b", "err", err)
	l.Error("c", "error", gerr.Error())
	l.Info("d", slog.Any("err", saveErr))
	l.Info("e", slog.String("err", g.lastErr))
	l.With("err", fmt.Sprint(err)).Info("f")
	l.Warn("g", "err", cut(err.Error(), 200))
	log.Fatal(err)

	l.WarnContext(ctx, "ok", logerr.Err(err))
	l.Warn("ok", "err", logerr.Text(err))
	l.Warn("ok", "err", cut(logerr.Text(err), 200))
	l.Warn("ok", errAttrs(err)...)
	http.Error(w, err.Error(), 400)
	_ = fmt.Errorf("x: %w", err)
	_ = errors.New(err.Error())
	log.Fatal(logerr.Text(err))
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, s := range unmasked(fset, f) {
		pos := strings.SplitN(s, ":", 3)
		var n int
		for _, c := range pos[1] {
			n = n*10 + int(c-'0')
		}
		lines = append(lines, n)
	}
	lines = slices.Compact(lines)
	if want := []int{4, 5, 6, 7, 8, 9, 10, 11}; !slices.Equal(lines, want) {
		t.Errorf("the guard found lines %v, want %v", lines, want)
	}
}

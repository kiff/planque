package planque

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// publishedRoutineRoutes reads docs/routine-routes.json, the list apps check
// their own routine calls against.
func publishedRoutineRoutes(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "routine-routes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Routes []string `json:"routes"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Routes
}

// routesSignedAsRoutine reads the package's own code: each route mux.HandleFunc
// registers whose handler is s.signed(…) or s.signedFor(…), or a method of the
// server that calls s.signed, s.signedFor or s.verifySigned itself (the
// account's erase and enrolment do). s.signedSafe is not routine.
func routesSignedAsRoutine(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var parsed []*ast.File
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		pf, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, pf)
	}
	serverMethod := func(e ast.Expr) string {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok {
			return ""
		}
		if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "s" {
			return ""
		}
		return sel.Sel.Name
	}
	routine := map[string]bool{"signed": true, "signedFor": true, "verifySigned": true}
	// Methods whose own body calls a routine check.
	checksItself := map[string]bool{}
	for _, pf := range parsed {
		for _, d := range pf.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok && routine[serverMethod(c.Fun)] {
					checksItself[fn.Name.Name] = true
				}
				return true
			})
		}
	}
	var out []string
	for _, pf := range parsed {
		ast.Inspect(pf, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || len(c.Args) != 2 {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "HandleFunc" {
				return true
			}
			lit, ok := c.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			route, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			switch h := c.Args[1].(type) {
			case *ast.CallExpr:
				if m := serverMethod(h.Fun); m == "signed" || m == "signedFor" {
					out = append(out, route)
				}
			case *ast.SelectorExpr:
				if checksItself[serverMethod(h)] {
					out = append(out, route)
				}
			}
			return true
		})
	}
	slices.Sort(out)
	return out
}

// TestRoutineRoutesArePublished fails when a route becomes routine, or stops
// being, without docs/routine-routes.json saying so: the apps read that list to
// sign each routine call in a window.
func TestRoutineRoutesArePublished(t *testing.T) {
	code := routesSignedAsRoutine(t)
	published := slices.Clone(publishedRoutineRoutes(t))
	slices.Sort(published)
	if len(code) == 0 {
		t.Fatal("found no routine route in the code")
	}
	for _, r := range code {
		if !slices.Contains(published, r) {
			t.Errorf("%s is routine in the code but not in docs/routine-routes.json", r)
		}
	}
	for _, r := range published {
		if !slices.Contains(code, r) {
			t.Errorf("%s is in docs/routine-routes.json but not routine in the code", r)
		}
	}
	if len(slices.Compact(slices.Clone(published))) != len(published) {
		t.Error("docs/routine-routes.json lists a route twice")
	}
}

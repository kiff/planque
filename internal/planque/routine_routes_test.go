package planque

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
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

// publishedSafeWhen reads docs/routine-routes.json's safe_when: the routine
// routes that are safe for one value of their switch, by route.
func publishedSafeWhen(t *testing.T) map[string]map[string]bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "routine-routes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		SafeWhen map[string]map[string]bool `json:"safe_when"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.SafeWhen
}

// routesSignedAsRoutine reads the package's own code: each route mux.HandleFunc
// registers whose handler is s.signed(…), s.signedFor(…) or s.signedSwitch(…)
// (routine for on), or a method of the server that calls s.signed, s.signedFor
// or s.verifySigned itself (the account's erase and enrolment do).
// s.signedSafe is not routine.
func routesSignedAsRoutine(t *testing.T) []string {
	out, _ := routesSignedFromCode(t)
	return out
}

// routesSignedFromCode is routesSignedAsRoutine, and beside it each
// s.signedSwitch route's switch: its field and the value that's safe, as the
// code passes them.
func routesSignedFromCode(t *testing.T) ([]string, map[string]map[string]bool) {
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
	switches := map[string]map[string]bool{}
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
			h := c.Args[1]
			// webCORS only adds the web's CORS headers (web_cors.go): the
			// route is what it wraps.
			if w, ok := h.(*ast.CallExpr); ok && len(w.Args) == 1 {
				if id, ok := w.Fun.(*ast.Ident); ok && id.Name == "webCORS" {
					h = w.Args[0]
				}
			}
			switch h := h.(type) {
			case *ast.CallExpr:
				switch serverMethod(h.Fun) {
				case "signed", "signedFor":
					out = append(out, route)
				case "signedSwitch":
					out = append(out, route)
					field, ok1 := h.Args[1].(*ast.BasicLit)
					safe, ok2 := h.Args[2].(*ast.Ident)
					if !ok1 || !ok2 || (safe.Name != "true" && safe.Name != "false") {
						t.Fatalf("%s: signedSwitch's field and safe value aren't literals", route)
					}
					name, err := strconv.Unquote(field.Value)
					if err != nil {
						t.Fatal(err)
					}
					switches[route] = map[string]bool{name: safe.Name == "true"}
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
	return out, switches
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

// TestSafeWhenIsPublished fails when a route's off is safe in the code and
// docs/routine-routes.json doesn't say for which value, or says another: the
// apps read safe_when to sign an off with the device key alone, and every
// other body of that route, its on, in a window. Each such route stays in the
// routine list, so the apps' scans still find its on sends.
func TestSafeWhenIsPublished(t *testing.T) {
	routine, code := routesSignedFromCode(t)
	published := publishedSafeWhen(t)
	if len(code) == 0 {
		t.Fatal("found no signedSwitch route in the code")
	}
	if !maps.EqualFunc(code, published, maps.Equal) {
		t.Errorf("safe_when in the code %v, in docs/routine-routes.json %v", code, published)
	}
	listed := publishedRoutineRoutes(t)
	for route := range published {
		if !slices.Contains(routine, route) || !slices.Contains(listed, route) {
			t.Errorf("%s: in safe_when but not a published routine route", route)
		}
	}
}

package planque

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// lenientBodies are the handlers that read a request body and decode it
// without decodeStrict, each with why. Every other handler that reads a body
// decodes it with decodeStrict, which refuses a field it doesn't read, by name.
// A new handler chooses: decodeStrict, or a line here with its reason.
var lenientBodies = map[string]string{
	"relay":           "an MCP client's JSON-RPC message, the protocol's own fields, forwarded",
	"telegramWebhook": "Telegram's update: Telegram's fields, which grow without notice",

	// Not yet read: what each caller sends, before it can be made strict
	// without refusing a client already deployed.
	"extensionUnpair":     "the Chrome extension's; shipped versions send it (counts its keys already)",
	"postChromeLook":      "the Chrome extension's; shipped versions send it",
	"postChromeShot":      "the Chrome extension's; shipped versions send it",
	"reviewCatalogEntry":  "the catalog's review: its caller's fields not yet read",
	"signCatalogEntry":    "the catalog's signing: its caller's fields not yet read",
	"readCatalogEntry":    "the catalog's entry read: its caller's fields not yet read",
	"confirmHalt":         "a halt's confirmation: its caller's fields not yet read",
	"setManagedMark":      "a managed mark: its caller's fields not yet read",
	"withdrawManagedMark": "a managed mark's withdrawal: its caller's fields not yet read",
	"paySites":            "the pay worker's: its fields not yet read",
	"payClaim":            "the pay worker's: its fields not yet read",
	"payReport":           "the pay worker's: its fields not yet read",
}

// Every handler that reads a request body (its *http.Request's Body, or
// readBody) and decodes JSON from it either calls decodeStrict or is in
// lenientBodies; and every name there is such a handler, so the list never
// keeps one that went strict or went away.
func TestEveryBodyIsDecodedStrictlyOrNamed(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var lenient []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if readsBody(fn) && decodesJSON(fn.Body) && !calls(fn.Body, "decodeStrict") {
				lenient = append(lenient, fn.Name.Name)
			}
		}
	}
	sort.Strings(lenient)
	found := map[string]bool{}
	for _, name := range lenient {
		found[name] = true
		if lenientBodies[name] == "" {
			t.Errorf("%s decodes a request body without decodeStrict: use it, or name it in lenientBodies with why", name)
		}
	}
	for name := range lenientBodies {
		if !found[name] {
			t.Errorf("lenientBodies names %s, which no longer decodes a body leniently: take it off", name)
		}
	}
}

// readsBody says fn reads a request's body: .Body on an *http.Request
// parameter of fn or of a handler it returns (a closure), or a call to
// readBody.
func readsBody(fn *ast.FuncDecl) bool {
	reqs := map[string]bool{}
	requestParams := func(ft *ast.FuncType) {
		for _, p := range ft.Params.List {
			if star, ok := p.Type.(*ast.StarExpr); ok {
				if sel, ok := star.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Request" {
					for _, n := range p.Names {
						reqs[n.Name] = true
					}
				}
			}
		}
	}
	requestParams(fn.Type)
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			requestParams(lit.Type)
		}
		return true
	})
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Body" {
			if id, ok := sel.X.(*ast.Ident); ok && reqs[id.Name] {
				found = true
			}
		}
		return !found
	})
	return found || calls(fn.Body, "readBody")
}

// decodesJSON says body calls json.Unmarshal or json.NewDecoder.
func decodesJSON(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "json" && (sel.Sel.Name == "Unmarshal" || sel.Sel.Name == "NewDecoder") {
				found = true
			}
		}
		return !found
	})
	return found
}

// calls says body calls the function or method named name.
func calls(body *ast.BlockStmt, name string) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			switch f := c.Fun.(type) {
			case *ast.Ident:
				found = found || f.Name == name
			case *ast.SelectorExpr:
				found = found || f.Sel.Name == name
			}
		}
		return !found
	})
	return found
}

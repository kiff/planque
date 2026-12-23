package planque

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// lenientBodies are the functions that hold a request's body and call no
// strict reader (decodeStrict, plainKeys, decodeSwitch), each with why.
// Anywhere else, a field planque doesn't read is refused, by name. A new place
// chooses: a strict reader, or a line here with its reason.
var lenientBodies = map[string]string{
	"relay":            "an MCP client's JSON-RPC: the protocol's envelope, its params forwarded as they came",
	"telegramWebhook":  "Telegram's update: Telegram's fields, which grow without notice",
	"connectorWebhook": "the provider's event, parsed by its own package after its signature over the raw bytes is checked",
	"signedKindOf":     "a kindOf passed in: a fixed kind, or decodeSwitch's, which refuses all but its one key (signedAs, signedSwitch)",
	"tapped":           "hands it whole to the step it opens, which reads it strictly (approve, confirm)",
	"readBody":         "gives the bytes alone: whoever calls it holds them",
	"readSmall":        "gives the bytes alone: whoever calls it holds them",
}

// strictReaders read a body and refuse what they don't read.
var strictReaders = map[string]bool{"decodeStrict": true, "plainKeys": true, "decodeSwitch": true}

// A function holds a request's body when it names one: an *http.Request's
// Body or its form's parsers, a signedRequest's body, or what readBody and
// readSmall give.
func holdsBody(fn *ast.FuncDecl) (holds, strict bool) {
	requests := map[string]bool{}
	ast.Inspect(fn, func(n ast.Node) bool {
		if f, ok := n.(*ast.Field); ok {
			if star, ok := f.Type.(*ast.StarExpr); ok {
				if sel, ok := star.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Request" {
					for _, name := range f.Names {
						requests[name.Name] = true
					}
				}
			}
		}
		return true
	})
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok {
				switch n.Sel.Name {
				case "Body", "ParseForm", "ParseMultipartForm", "FormValue", "PostFormValue", "FormFile", "MultipartReader":
					holds = holds || requests[x.Name]
				case "body":
					holds = holds || x.Name == "sr"
				}
			}
		case *ast.CallExpr:
			if f, ok := n.Fun.(*ast.Ident); ok {
				holds = holds || f.Name == "readBody" || f.Name == "readSmall"
				strict = strict || strictReaders[f.Name]
			}
		}
		return true
	})
	return holds, strict
}

// Every function that holds a request's body reads it strictly, or is named
// in lenientBodies; and every name there still is one, so the list never keeps
// a place that went strict or went away.
func TestEveryBodyIsReadStrictlyOrNamed(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	fset, found, strictly := token.NewFileSet(), map[string]bool{}, 0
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
			holds, strict := holdsBody(fn)
			if holds && strict {
				strictly++
			}
			if !holds || strict {
				continue
			}
			found[fn.Name.Name] = true
			if lenientBodies[fn.Name.Name] == "" {
				t.Errorf("%s (%s) holds a request's body and calls no strict reader: use decodeStrict, or name it in lenientBodies with why", fn.Name.Name, fset.Position(fn.Pos()))
			}
		}
	}
	for name := range lenientBodies {
		if !found[name] {
			t.Errorf("lenientBodies names %s, which reads strictly now or is gone: take it off", name)
		}
	}
	if strictly < 20 {
		t.Fatalf("%d functions read a body strictly: the check reads nothing", strictly)
	}
}

// decodeKnown takes a field it doesn't read: it is the pay routes' alone,
// whose worker is deployed apart. Any other caller reads strictly.
func TestOnlyThePayRoutesReadWithDecodeKnown(t *testing.T) {
	pay := map[string]bool{"paySites": true, "payClaim": true, "payReport": true}
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	found := 0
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
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "decodeKnown" {
						found++
						if !pay[fn.Name.Name] {
							t.Errorf("%s reads with decodeKnown: only the pay routes do", fn.Name.Name)
						}
					}
				}
				return true
			})
		}
	}
	if found != 3 {
		t.Errorf("decodeKnown is called %d times, want the 3 pay routes", found)
	}
}

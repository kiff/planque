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

// lenientBodies are the functions where a request body's bytes are read
// otherwise than by a strict reader (decodeStrict, plainKeys, decodeSwitch),
// each with why. Anywhere else, a field planque doesn't read is refused, by
// name. A new place chooses: a strict reader, or a line here with its reason.
var lenientBodies = map[string]string{
	"relay":            "an MCP client's JSON-RPC: the protocol's envelope, its params forwarded as they came",
	"telegramWebhook":  "Telegram's update: Telegram's fields, which grow without notice",
	"connectorWebhook": "the provider's event, parsed by its own package after its signature over the raw bytes is checked",
	"signedKindOf":     "a kindOf passed in: a fixed kind, or decodeSwitch's, which refuses all but its one key (signedAs, signedSwitch)",

	// The pay worker's three routes: the pay task image and planque are
	// deployed apart, so a field one side doesn't know yet must not refuse
	// the other; a body that can be read two ways is refused (plainKeys).
	"decodeKnown": "the pay worker's: deployed apart from planque (version skew); a body read two ways refused",

	// Not yet read: what each caller sends, before it can be made strict
	// without refusing a client already deployed.
	"extensionUnpair":     "the Chrome extension's; shipped versions send it (it counts its keys already)",
	"postChromeLook":      "the Chrome extension's; shipped versions send it",
	"postChromeShot":      "the Chrome extension's; shipped versions send it",
	"reviewCatalogEntry":  "the catalog's review: its caller's fields not yet read",
	"signCatalogEntry":    "the catalog's signing: its caller's fields not yet read",
	"readCatalogEntry":    "the catalog's entry read: its caller's fields not yet read",
	"confirmHalt":         "a halt's confirmation: to be made strict next (KIFF sends agent and halted_at, the two it reads)",
	"setManagedMark":      "a managed mark: to be made strict next (no caller in code; the docs' fields are the ones it reads)",
	"withdrawManagedMark": "a managed mark's withdrawal: to be made strict next, with setManagedMark",
}

// Every place a request body's bytes land (bodyLandings: followed from the
// request through planque's own functions, a re-bound request, a body
// reader, a signed request's body) is a strict reader, a step that passes
// the bytes on, a check over them as bytes, or a function named in
// lenientBodies; and every name there still is one, so the list never keeps
// a place that went strict or went away.
func TestEveryBodyIsDecodedStrictlyOrNamed(t *testing.T) {
	landings, err := bodyLandings(".")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	var unnamed []string
	for _, l := range landings {
		found[l.fn] = true
		if lenientBodies[l.fn] == "" {
			unnamed = append(unnamed, l.fn+" ("+l.at.String()+", "+l.callee+")")
		}
	}
	sort.Strings(unnamed)
	for _, u := range unnamed {
		t.Errorf("%s reads a request body leniently: use decodeStrict, or name it in lenientBodies with why", u)
	}
	for name := range lenientBodies {
		if !found[name] {
			t.Errorf("lenientBodies names %s, where no body is read leniently any more: take it off", name)
		}
	}
	if len(landings) == 0 || !strings.Contains(landings[0].at.Filename, ".go") {
		t.Fatal("no landing found: the tracer reads nothing")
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

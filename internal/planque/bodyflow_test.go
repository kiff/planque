package planque

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
)

// A request body's bytes, followed through planque's source: where each one
// lands. Bytes are an *http.Request's Body (a parameter's, a returned
// handler's, or a request re-bound from one: q := r, r.WithContext), a
// signedRequest's body, what a body reader returns (a function returning
// []byte that reads a request's Body: readBody, readSmall), and a variable
// they are read, limited or trimmed into. Passed to one of planque's own
// functions, they are followed into it.

// strictReaders read a body and refuse what they don't read, by name.
var strictReaders = map[string]bool{"decodeStrict": true, "plainKeys": true, "decodeSwitch": true}

// byteSteps pass the bytes on unchanged (read, limited, trimmed, wrapped).
var byteSteps = map[string]bool{
	"io.ReadAll": true, "io.LimitReader": true, "http.MaxBytesReader": true, "bytes.NewReader": true,
	"bytes.TrimSpace": true, "strings.TrimSpace": true, "string": true, "[]conversion": true,
}

// byteChecks read the bytes as bytes, never their fields: a length, a
// signature over them.
var byteChecks = map[string]bool{"len": true, "s.verifySigned": true, "s.verifySignedAs": true, "connector.VerifyWebhook": true}

// requestParsers are an *http.Request's methods that parse its body.
var requestParsers = map[string]bool{"ParseForm": true, "ParseMultipartForm": true, "FormValue": true, "PostFormValue": true, "FormFile": true, "MultipartReader": true}

// bodyLanding is a call a body's bytes reach that reads them otherwise: a
// lenient parse, or a function this test can't follow.
type bodyLanding struct {
	fn, callee string
	at         token.Position
}

type flow struct {
	fset    *token.FileSet
	fns     map[string]*ast.FuncDecl // by name; a name two declare is ambiguous
	readers map[string]bool
	seen    map[string]bool
	out     []bodyLanding
}

// bodyLandings lists every place in dir's package a request body's bytes
// land, other than a strict reader, a byte step or a byte check.
func bodyLandings(dir string) ([]bodyLanding, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	f := &flow{fset: token.NewFileSet(), fns: map[string]*ast.FuncDecl{}, readers: map[string]bool{}, seen: map[string]bool{}}
	var all []*ast.FuncDecl
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(f.fset, name, nil, 0)
		if err != nil {
			return nil, err
		}
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				all = append(all, fn)
				if _, two := f.fns[fn.Name.Name]; two {
					f.fns[fn.Name.Name] = nil
				} else {
					f.fns[fn.Name.Name] = fn
				}
			}
		}
	}
	for _, fn := range all {
		if returnsBytes(fn.Type) && readsRequestBody(fn) {
			f.readers[fn.Name.Name] = true
		}
	}
	for _, fn := range all {
		if !f.readers[fn.Name.Name] {
			f.walk(fn, nil)
		}
	}
	return f.out, nil
}

func returnsBytes(ft *ast.FuncType) bool {
	if ft.Results == nil {
		return false
	}
	for _, r := range ft.Results.List {
		if a, ok := r.Type.(*ast.ArrayType); ok && a.Len == nil {
			if id, ok := a.Elt.(*ast.Ident); ok && id.Name == "byte" {
				return true
			}
		}
	}
	return false
}

// paramsOf are fn's (and its function literals') parameter names whose type
// is named typ (or a pointer to it): "Request" (any package's), "signedRequest".
func paramsOf(fn *ast.FuncDecl, typ string) map[string]bool {
	names := map[string]bool{}
	add := func(ft *ast.FuncType) {
		for _, p := range ft.Params.List {
			t := p.Type
			if star, ok := t.(*ast.StarExpr); ok {
				t = star.X
			}
			match := false
			switch x := t.(type) {
			case *ast.SelectorExpr:
				match = x.Sel.Name == typ
			case *ast.Ident:
				match = x.Name == typ
			}
			for _, n := range p.Names {
				if match {
					names[n.Name] = true
				}
			}
		}
	}
	add(fn.Type)
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			add(lit.Type)
		}
		return true
	})
	return names
}

// requests are fn's *http.Request parameters and every request re-bound from
// one (q := r, r2 := r.WithContext(ctx), r = r.Clone(ctx)).
func requests(fn *ast.FuncDecl) map[string]bool {
	reqs := paramsOf(fn, "Request")
	for changed := true; changed; {
		changed = false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Rhs) != len(as.Lhs) {
				return true
			}
			for i, rhs := range as.Rhs {
				if c, ok := rhs.(*ast.CallExpr); ok {
					if sel, ok := c.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "WithContext" || sel.Sel.Name == "Clone") {
						rhs = sel.X
					}
				}
				if id, ok := rhs.(*ast.Ident); ok && reqs[id.Name] {
					if l, ok := as.Lhs[i].(*ast.Ident); ok && l.Name != "_" && !reqs[l.Name] {
						reqs[l.Name], changed = true, true
					}
				}
			}
			return true
		})
	}
	return reqs
}

func readsRequestBody(fn *ast.FuncDecl) bool {
	reqs, hit := requests(fn), false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Body" {
			if id, ok := sel.X.(*ast.Ident); ok && reqs[id.Name] {
				hit = true
			}
		}
		return !hit
	})
	return hit
}

func calleeName(e ast.Expr) string {
	switch f := e.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		if id, ok := f.X.(*ast.Ident); ok {
			return id.Name + "." + f.Sel.Name
		}
		return "." + f.Sel.Name
	case *ast.ArrayType:
		return "[]conversion"
	case *ast.IndexExpr:
		return calleeName(f.X)
	}
	return "?"
}

// own is the package function a call in fn names, if it is one this test can
// follow: never a function fn was handed (a parameter of the same name).
func (f *flow) own(fn *ast.FuncDecl, c *ast.CallExpr) *ast.FuncDecl {
	switch x := c.Fun.(type) {
	case *ast.Ident:
		if isParam(fn, x.Name) {
			return nil
		}
		return f.fns[x.Name]
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && id.Name == "s" {
			return f.fns[x.Sel.Name]
		}
	}
	return nil
}

// walk follows the bytes through fn, from its own sources and from the
// parameters named in tainted (bytes passed in by a caller).
func (f *flow) walk(fn *ast.FuncDecl, tainted []string) {
	key := fn.Name.Name + "|" + strings.Join(tainted, ",")
	if f.seen[key] {
		return
	}
	f.seen[key] = true
	reqs, signed := requests(fn), paramsOf(fn, "signedRequest")
	vars := map[string]bool{}
	for _, t := range tainted {
		vars[t] = true
	}
	// bytes says e is a body's bytes, or carries them unchanged.
	var bytesIn func(e ast.Expr) bool
	bytesIn = func(e ast.Expr) bool {
		switch x := e.(type) {
		case *ast.ParenExpr:
			return bytesIn(x.X)
		case *ast.Ident:
			return vars[x.Name]
		case *ast.SelectorExpr:
			id, ok := x.X.(*ast.Ident)
			return ok && (x.Sel.Name == "Body" && reqs[id.Name] || x.Sel.Name == "body" && signed[id.Name])
		case *ast.CallExpr:
			name := calleeName(x.Fun)
			if f.readers[name] {
				return true
			}
			if byteSteps[name] {
				// http.MaxBytesReader(w, r.Body, n) carries them in its second.
				for _, a := range x.Args {
					if bytesIn(a) {
						return true
					}
				}
			}
		}
		return false
	}
	for changed := true; changed; {
		changed = false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Rhs) == 0 {
				return true
			}
			if bytesIn(as.Rhs[0]) {
				if id, ok := as.Lhs[0].(*ast.Ident); ok && id.Name != "_" && !vars[id.Name] {
					vars[id.Name], changed = true, true
				}
			}
			return true
		})
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		name := calleeName(c.Fun)
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && requestParsers[sel.Sel.Name] {
			if id, ok := sel.X.(*ast.Ident); ok && reqs[id.Name] {
				f.out = append(f.out, bodyLanding{fn.Name.Name, name, f.fset.Position(c.Pos())})
				return true
			}
		}
		if f.readers[name] || strictReaders[name] || byteSteps[name] || byteChecks[name] {
			return true
		}
		for i, a := range c.Args {
			if lit, ok := a.(*ast.CompositeLit); ok {
				// A signedRequest handed on: its handler is followed on its own.
				if id, ok := lit.Type.(*ast.Ident); ok && id.Name == "signedRequest" {
					continue
				}
			}
			if !bytesIn(a) {
				continue
			}
			if callee := f.own(fn, c); callee != nil {
				if p := paramName(callee, i); p != "" {
					f.walk(callee, []string{p})
					continue
				}
			}
			f.out = append(f.out, bodyLanding{fn.Name.Name, name, f.fset.Position(c.Pos())})
		}
		return true
	})
}

// isParam says name is a parameter of fn or of a function literal in it.
func isParam(fn *ast.FuncDecl, name string) bool {
	found := false
	check := func(ft *ast.FuncType) {
		for _, p := range ft.Params.List {
			for _, n := range p.Names {
				found = found || n.Name == name
			}
		}
	}
	check(fn.Type)
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			check(lit.Type)
		}
		return true
	})
	return found
}

// paramName is fn's i-th parameter's name ("" past the end or unnamed).
func paramName(fn *ast.FuncDecl, i int) string {
	n := 0
	for _, p := range fn.Type.Params.List {
		for _, name := range p.Names {
			if n == i {
				return name.Name
			}
			n++
		}
		if len(p.Names) == 0 {
			if n == i {
				return ""
			}
			n++
		}
	}
	return ""
}

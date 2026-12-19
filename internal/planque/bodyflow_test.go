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
	"append": true, "copy": true, "json.Marshal": true, "fmt.Sprint": true, "fmt.Sprintf": true,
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
		if returnsRaw(fn.Type) && readsRequestBody(fn) {
			f.readers[fn.Name.Name] = true
		}
	}
	for _, fn := range all {
		f.walk(fn, nil)
	}
	return f.out, nil
}

// returnsRaw says ft's first result is raw bytes: []byte, json.RawMessage
// or a reader. A body reader is a function that returns them from a request.
func returnsRaw(ft *ast.FuncType) bool {
	if ft.Results == nil || len(ft.Results.List) == 0 {
		return false
	}
	switch t := ft.Results.List[0].Type.(type) {
	case *ast.ArrayType:
		id, ok := t.Elt.(*ast.Ident)
		return ok && t.Len == nil && id.Name == "byte"
	case *ast.SelectorExpr:
		return t.Sel.Name == "RawMessage" || t.Sel.Name == "Reader" || t.Sel.Name == "ReadCloser"
	}
	return false
}

// returnsBytes says one of ft's results can carry bytes on: raw bytes or a
// string.
func returnsBytes(ft *ast.FuncType) bool {
	if ft.Results == nil {
		return false
	}
	for _, r := range ft.Results.List {
		switch t := r.Type.(type) {
		case *ast.ArrayType:
			if id, ok := t.Elt.(*ast.Ident); ok && t.Len == nil && id.Name == "byte" {
				return true
			}
		case *ast.Ident:
			if t.Name == "string" {
				return true
			}
		case *ast.SelectorExpr:
			if t.Sel.Name == "RawMessage" || t.Sel.Name == "Reader" || t.Sel.Name == "ReadCloser" {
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
// parameters named in tainted (bytes passed in by a caller). It fails closed:
// an expression carries the bytes if any part of it does (a slice, a field,
// an index, a conversion, a call of another package's), except a call whose
// result is a verdict on them (a strict reader, a check over the bytes, a
// length) or one of planque's own functions that returns no bytes. A variable
// is the bytes when any value assigned to it is (:=, =, var; every slot a
// multi-value call fills, but err), and so is a buffer they are read or
// written into (r.Body.Read(buf), io.ReadFull, buf.Write).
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
	var bytesIn func(e ast.Node) bool
	bytesIn = func(e ast.Node) bool {
		hit := false
		ast.Inspect(e, func(n ast.Node) bool {
			if hit {
				return false
			}
			switch x := n.(type) {
			case *ast.Ident:
				hit = vars[x.Name]
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && (x.Sel.Name == "Body" && reqs[id.Name] || x.Sel.Name == "body" && signed[id.Name]) {
					hit = true
				}
			case *ast.CallExpr:
				// Only a step that passes the bytes on carries them: a body
				// reader, a byte step, a pass-through method on the bytes, or
				// planque's own function returning bytes from them. Any other
				// call they reach is a landing, judged where it is; what it
				// returns is its own reading, not the bytes.
				name := calleeName(x.Fun)
				if f.isReader(fn, x) {
					hit = true
					return false
				}
				if byteSteps[name] {
					return true
				}
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok && passThrough[sel.Sel.Name] {
					return true
				}
				if callee := f.own(fn, x); callee != nil && returnsBytes(callee.Type) {
					return true
				}
				return false
			case *ast.FuncLit:
				return false
			}
			return true
		})
		return hit
	}
	taint := func(e ast.Expr) bool {
		if u, ok := e.(*ast.UnaryExpr); ok {
			e = u.X
		}
		if id, ok := e.(*ast.Ident); ok && id.Name != "_" && id.Name != "err" && !vars[id.Name] {
			vars[id.Name] = true
			return true
		}
		return false
	}
	assign := func(lhs []ast.Expr, rhs []ast.Expr) bool {
		changed := false
		if len(lhs) == len(rhs) {
			for i := range lhs {
				if bytesIn(rhs[i]) && taint(lhs[i]) {
					changed = true
				}
			}
			return changed
		}
		for _, r := range rhs {
			if bytesIn(r) {
				for _, l := range lhs {
					changed = taint(l) || changed
				}
			}
		}
		return changed
	}
	for changed := true; changed; {
		changed = false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				changed = assign(x.Lhs, x.Rhs) || changed
			case *ast.ValueSpec:
				var lhs []ast.Expr
				for _, id := range x.Names {
					lhs = append(lhs, id)
				}
				changed = assign(lhs, x.Values) || changed
			case *ast.RangeStmt:
				if bytesIn(x.X) {
					if x.Value != nil {
						changed = taint(x.Value) || changed
					}
				}
			case *ast.CallExpr:
				// Bytes read or written into a buffer make it the bytes.
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok && fillsBuffer(sel.Sel.Name) {
					if bytesIn(sel.X) || anyArg(x, bytesIn) {
						changed = taint(sel.X) || changed
						for _, a := range x.Args {
							changed = taint(a) || changed
						}
					}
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
		if f.isReader(fn, c) || strictReaders[name] || byteSteps[name] || byteChecks[name] || name == "cap" {
			return true
		}
		// A method on the bytes (dec.Decode): a landing like a call.
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && bytesIn(sel.X) && !fillsBuffer(sel.Sel.Name) && !passThrough[sel.Sel.Name] {
			f.out = append(f.out, bodyLanding{fn.Name.Name, name, f.fset.Position(c.Pos())})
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
			break
		}
		return true
	})
}

// passThrough names a method that hands its receiver's bytes back (a
// buffer's Bytes or String).
var passThrough = map[string]bool{"Bytes": true, "String": true}

// fillsBuffer names a method that reads or writes bytes into its receiver or
// an argument (r.Body.Read(buf), buf.Write(raw), buf.ReadFrom(r.Body)).
func fillsBuffer(name string) bool {
	switch name {
	case "Read", "ReadFrom", "Write", "WriteString", "ReadFull", "ReadAtLeast", "Copy", "CopyN":
		return true
	}
	return false
}

func anyArg(c *ast.CallExpr, in func(ast.Node) bool) bool {
	for _, a := range c.Args {
		if in(a) {
			return true
		}
	}
	return false
}

// isReader says c calls a body reader (a function or a method of planque's
// returning bytes it reads from a request's Body), by its own name.
func (f *flow) isReader(fn *ast.FuncDecl, c *ast.CallExpr) bool {
	switch x := c.Fun.(type) {
	case *ast.Ident:
		return !isParam(fn, x.Name) && f.readers[x.Name]
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && id.Name == "s" {
			return f.readers[x.Sel.Name]
		}
	}
	return false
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

package planque

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

// A request body's bytes, followed through planque's source to every place
// they land. It fails closed: what it can't follow is a landing.
//
// A request is an *http.Request parameter (a function's, or a returned
// handler's) and anything holding one: a variable it is assigned to (:=, =,
// var), its WithContext or Clone, a struct literal or field holding it. Its
// Body, a signedRequest's body and a request's form parsers are the bytes'
// sources.
//
// The bytes are carried by any expression any part of which carries them,
// and by a variable when they reach its root through an assignment (a field,
// an index or a pointer of it included), a copy into it, a channel send, a
// buffer filled with them, or a closure that refers to them. A call carries
// them on only when it is a step that passes bytes on, a buffer's Bytes or
// String, a closure that carries them, or one of planque's own functions
// that, walked with them, returns something that carries them (whatever its
// result type: a body reader is such a function). Any other call they reach
// is a landing, judged where it is: what it returns is its own reading.

// strictReaders read a body and refuse what they don't read, by name.
var strictReaders = map[string]bool{"decodeStrict": true, "plainKeys": true, "decodeSwitch": true}

// byteSteps pass the bytes on unchanged (read, limited, trimmed, wrapped,
// formatted).
var byteSteps = map[string]bool{
	"append": true, "copy": true, "json.Marshal": true, "fmt.Sprint": true, "fmt.Sprintf": true,
	"io.ReadAll": true, "io.LimitReader": true, "http.MaxBytesReader": true, "bytes.NewReader": true,
	"bytes.TrimSpace": true, "strings.TrimSpace": true, "string": true, "[]conversion": true,
	"io.NopCloser": true, "io.TeeReader": true, "bytes.NewBuffer": true, "strings.NewReader": true,
}

// byteChecks read the bytes as bytes, never their fields: a length, a
// signature over them. A method is matched by its name.
var byteChecks = map[string]bool{"len": true, "cap": true, ".verifySigned": true, ".verifySignedAs": true, "connector.VerifyWebhook": true}

// requestParsers are an *http.Request's methods that parse its body.
var requestParsers = map[string]bool{"ParseForm": true, "ParseMultipartForm": true, "FormValue": true, "PostFormValue": true, "FormFile": true, "MultipartReader": true}

// passThrough names a method that hands its receiver's bytes back.
var passThrough = map[string]bool{"Bytes": true, "String": true}

// fillsBuffer names a call that reads or writes bytes into its receiver or
// an argument (r.Body.Read(buf), buf.Write(raw), io.ReadFull(r.Body, buf)).
var fillsBuffer = map[string]bool{"Read": true, "ReadFrom": true, "Write": true, "WriteString": true, "ReadFull": true, "ReadAtLeast": true, "Copy": true, "CopyN": true}

// bodyLanding is a call a body's bytes reach that reads them otherwise: a
// lenient parse, or a function this test can't follow.
type bodyLanding struct {
	fn, callee string
	at         token.Position
}

type flow struct {
	fset    *token.FileSet
	fns     map[string]*ast.FuncDecl // by name; a name two declare is ambiguous (nil)
	imports map[string]bool          // the package names files import: never a variable
	memo    map[string]bool          // a walk's answer: does fn return the bytes
	busy    map[string]bool
	out     []bodyLanding
}

// bodyLandings lists every place in dir's package a request body's bytes
// land, other than a strict reader, a byte step or a byte check.
func bodyLandings(dir string) ([]bodyLanding, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	f := &flow{fset: token.NewFileSet(), fns: map[string]*ast.FuncDecl{}, imports: map[string]bool{}, memo: map[string]bool{}, busy: map[string]bool{}}
	var all []*ast.FuncDecl
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(f.fset, name, nil, 0)
		if err != nil {
			return nil, err
		}
		for _, im := range file.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			n := p[strings.LastIndex(p, "/")+1:]
			if im.Name != nil {
				n = im.Name.Name
			}
			f.imports[n] = true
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
		f.walk(fn, nil)
	}
	return f.out, nil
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

// root is the variable an expression writes through: x of x, x.f, x[i],
// *x, &x, x[a:b].
func root(e ast.Expr) *ast.Ident {
	for {
		switch x := e.(type) {
		case *ast.Ident:
			return x
		case *ast.SelectorExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.SliceExpr:
			e = x.X
		case *ast.StarExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		case *ast.UnaryExpr:
			e = x.X
		default:
			return nil
		}
	}
}

// refersTo says e refers to one of names anywhere in it.
func refersTo(e ast.Node, names map[string]bool) bool {
	hit := false
	ast.Inspect(e, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && names[id.Name] {
			hit = true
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
	case *ast.ParenExpr:
		return calleeName(f.X)
	}
	return "?"
}

func methodName(c *ast.CallExpr) string {
	if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
		return sel.Sel.Name
	}
	return ""
}

// own is the package function or method a call in fn names, if it is one
// this test can follow: never a package's function, a variable or a
// parameter of the same name. ok is false for a name it can't place (two
// declare it), which fails closed.
func (f *flow) own(fn *ast.FuncDecl, c *ast.CallExpr, vars map[string]bool) (*ast.FuncDecl, bool) {
	var name string
	switch x := c.Fun.(type) {
	case *ast.Ident:
		if isParam(fn, x.Name) || vars[x.Name] {
			return nil, true
		}
		name = x.Name
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && f.imports[id.Name] {
			return nil, true
		}
		name = x.Sel.Name
	default:
		return nil, true
	}
	callee, known := f.fns[name]
	if !known {
		return nil, true // not planque's: another type's method, or a builtin
	}
	return callee, callee != nil
}

// walk follows the bytes through fn, from its own sources and from the
// parameters named in tainted, records where they land, and says whether fn
// returns something that carries them.
func (f *flow) walk(fn *ast.FuncDecl, tainted []string) bool {
	key := fn.Name.Name + "|" + strings.Join(tainted, ",")
	if done, ok := f.memo[key]; ok {
		return done
	}
	if f.busy[key] {
		// A call back into itself. Handed the bytes, it fails closed; handed
		// none, it can only carry them from a body it reads itself, which its
		// own walk sees as a source.
		return len(tainted) > 0
	}
	f.busy[key] = true
	defer delete(f.busy, key)

	reqs, signed := paramsOf(fn, "Request"), paramsOf(fn, "signedRequest")
	// The response a handler writes to is an output, never where the bytes
	// are kept.
	writers := paramsOf(fn, "ResponseWriter")
	vars := map[string]bool{}
	for _, t := range tainted {
		vars[t] = true
	}
	isRequest := func(e ast.Expr) bool {
		if c, ok := e.(*ast.CallExpr); ok {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "WithContext" || sel.Sel.Name == "Clone") {
				return refersTo(sel.X, reqs)
			}
			return false // a call's result is its own, never the request
		}
		return refersTo(e, reqs)
	}
	var carries func(e ast.Node) bool
	carries = func(e ast.Node) bool {
		hit := false
		ast.Inspect(e, func(n ast.Node) bool {
			if hit {
				return false
			}
			switch x := n.(type) {
			case *ast.Ident:
				hit = vars[x.Name]
			case *ast.SelectorExpr:
				if x.Sel.Name == "Body" && refersTo(x.X, reqs) || x.Sel.Name == "body" && refersTo(x.X, signed) {
					hit = true
				}
			case *ast.FuncLit:
				// A closure carries the bytes it captures: variables holding
				// them from outside. A body it reads itself (a returned
				// handler's own request) is a source inside it, followed there.
				outside := map[string]bool{}
				inside := declaredIn(x)
				for v := range vars {
					if !inside[v] {
						outside[v] = true
					}
				}
				hit = refersTo(x.Body, outside)
				return false
			case *ast.CallExpr:
				name, method := calleeName(x.Fun), methodName(x)
				switch {
				case strictReaders[name] || strictReaders[method] || byteChecks[name] || byteChecks["."+method]:
					return false // a verdict on the bytes, never the bytes
				case requestParsers[method] && refersTo(x.Fun, reqs):
					hit = true // the form's values are the body's
					return false
				case carries(x.Fun) && !passThrough[method] && !fillsBuffer[method]:
					if _, ok := x.Fun.(*ast.SelectorExpr); !ok {
						hit = true // a closure or function value carrying them, called
					}
					return false // a method on the bytes: a landing, its result its own
				case byteSteps[name] || passThrough[method]:
					return true
				}
				callee, ok := f.own(fn, x, vars)
				if !ok {
					hit = anyCarries(x, carries)
					return false
				}
				if callee != nil {
					hit = f.walk(callee, f.taintedParams(callee, x, carries))
				}
				return false
			}
			return true
		})
		return hit
	}
	// A pointer and what it points at are one place: p := &b makes a write
	// through *p a write to b, and the other way round.
	alias := map[string][]string{}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == len(as.Rhs) {
			for i, r := range as.Rhs {
				if u, ok := r.(*ast.UnaryExpr); ok && u.Op == token.AND {
					l, t := root(as.Lhs[i]), root(u.X)
					if l != nil && t != nil {
						alias[l.Name] = append(alias[l.Name], t.Name)
						alias[t.Name] = append(alias[t.Name], l.Name)
					}
				}
			}
		}
		return true
	})
	var mark func(name string) bool
	mark = func(name string) bool {
		if name == "_" || name == "err" || f.imports[name] || vars[name] || reqs[name] || writers[name] {
			return false
		}
		vars[name] = true
		for _, a := range alias[name] {
			mark(a)
		}
		return true
	}
	taint := func(e ast.Expr) bool {
		id := root(e)
		return id != nil && mark(id.Name)
	}
	rebind := func(e ast.Expr) bool {
		id := root(e)
		if id == nil || id.Name == "_" || reqs[id.Name] {
			return false
		}
		reqs[id.Name] = true
		return true
	}
	assign := func(lhs, rhs []ast.Expr) bool {
		changed := false
		pair := func(l, r ast.Expr) {
			if carries(r) {
				changed = taint(l) || changed
			}
			if isRequest(r) {
				changed = rebind(l) || changed
			}
		}
		if len(lhs) == len(rhs) {
			for i := range lhs {
				pair(lhs[i], rhs[i])
			}
			return changed
		}
		for _, r := range rhs {
			for _, l := range lhs {
				pair(l, r)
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
				if carries(x.X) && x.Value != nil {
					changed = taint(x.Value) || changed
				}
			case *ast.SendStmt:
				if carries(x.Value) {
					changed = taint(x.Chan) || changed
				}
			case *ast.CompositeLit:
				// A struct literal holding a request holds it.
			case *ast.CallExpr:
				method := methodName(x)
				in := anyCarries(x, carries) || carries(x.Fun)
				name := calleeName(x.Fun)
				switch {
				case !in, strictReaders[name], strictReaders[method], byteChecks[name], byteChecks["."+method]:
					// What a strict reader or a check writes is its own reading.
				case fillsBuffer[method] || name == "copy":
					if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
						changed = taint(sel.X) || changed
					}
					for _, a := range x.Args {
						changed = taint(a) || changed
					}
				default:
					// Planque's own, or any call, may write them through what
					// it's handed by address (fill(&h, b)).
					for _, a := range x.Args {
						if u, ok := a.(*ast.UnaryExpr); ok && u.Op == token.AND {
							if _, own := f.own(fn, x, vars); own {
								if callee, _ := f.own(fn, x, vars); callee != nil {
									changed = taint(a) || changed
								}
							}
						}
					}
				}
			}
			return true
		})
	}

	returns := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return true // its statements are fn's too; its returns are its own
		case *ast.ReturnStmt:
			for _, r := range x.Results {
				returns = returns || carries(r)
			}
		case *ast.CallExpr:
			f.landing(fn, x, reqs, vars, carries)
		}
		return true
	})
	f.memo[key] = returns
	return returns
}

// landing records c, in fn, when it reads the bytes otherwise than by a
// strict reader, a step that passes them on or a check over them; a call to
// planque's own function is followed instead.
func (f *flow) landing(fn *ast.FuncDecl, c *ast.CallExpr, reqs, vars map[string]bool, carries func(ast.Node) bool) {
	name, method := calleeName(c.Fun), methodName(c)
	at := func() { f.out = append(f.out, bodyLanding{fn.Name.Name, name, f.fset.Position(c.Pos())}) }
	if requestParsers[method] && refersTo(c.Fun, reqs) {
		at()
		return
	}
	if strictReaders[name] || strictReaders[method] || byteSteps[name] || byteChecks[name] || byteChecks["."+method] || fillsBuffer[method] {
		return
	}
	if sel, ok := c.Fun.(*ast.SelectorExpr); ok && !passThrough[method] {
		if id, isPkg := sel.X.(*ast.Ident); !(isPkg && f.imports[id.Name]) && carries(sel.X) {
			at() // a method on the bytes (dec.Decode)
			return
		}
	}
	if !anyCarries(c, carries) {
		return
	}
	switch callee, ok := f.own(fn, c, vars); {
	case !ok:
		at() // planque's, but a name it can't place
	case callee != nil:
		f.walk(callee, f.taintedParams(callee, c, carries))
	default:
		at()
	}
}

// taintedParams are callee's parameters that c hands the bytes to.
func (f *flow) taintedParams(callee *ast.FuncDecl, c *ast.CallExpr, carries func(ast.Node) bool) []string {
	var out []string
	for i, a := range c.Args {
		if carries(a) {
			if p := paramName(callee, i); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func anyCarries(c *ast.CallExpr, carries func(ast.Node) bool) bool {
	for _, a := range c.Args {
		if carries(a) {
			return true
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

// paramName is fn's i-th parameter's name ("" past the end or unnamed); a
// variadic last parameter takes every argument from its place on.
func paramName(fn *ast.FuncDecl, i int) string {
	var names []string
	for _, p := range fn.Type.Params.List {
		if len(p.Names) == 0 {
			names = append(names, "")
		}
		for _, n := range p.Names {
			names = append(names, n.Name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	if i >= len(names) {
		i = len(names) - 1
		if _, variadic := fn.Type.Params.List[len(fn.Type.Params.List)-1].Type.(*ast.Ellipsis); !variadic {
			return ""
		}
	}
	return names[i]
}

// declaredIn are the names a function literal declares itself: its
// parameters, and what it binds with := or var.
func declaredIn(lit *ast.FuncLit) map[string]bool {
	names := map[string]bool{}
	for _, p := range lit.Type.Params.List {
		for _, n := range p.Names {
			names[n.Name] = true
		}
	}
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, l := range x.Lhs {
					if id, ok := l.(*ast.Ident); ok {
						names[id.Name] = true
					}
				}
			}
		case *ast.ValueSpec:
			for _, id := range x.Names {
				names[id.Name] = true
			}
		}
		return true
	})
	return names
}

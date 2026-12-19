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
//
// Bytes stored where they outlive the call (a receiver's field, a package's
// variable) are a landing there. A fill is exempt only into a byte buffer
// (a bytes.Buffer, a strings.Builder, a []byte, io.Discard); into anything
// else it is a landing, or followed when it is planque's own method.
//
// Its stated limits, each a name rather than a type: a variable named err is
// never the bytes (it is the read's error); the strict readers are known by
// name (decodeStrict, plainKeys, decodeSwitch); planque's own Read or Write
// on a reader of the bytes is taken as a fill. TestEveryPlantedFormLands
// pins each form it follows, and must stay red if any goes.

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

// fillsBuffer names a method that reads or writes bytes into a buffer: only
// a fill whose destination is a byte buffer is exempt (fill).
var fillsBuffer = map[string]bool{"Read": true, "ReadFrom": true, "Write": true, "WriteString": true, "ReadFull": true, "ReadAtLeast": true, "Copy": true, "CopyN": true}

// bodyLanding is a call a body's bytes reach that reads them otherwise: a
// lenient parse, or a function this test can't follow.
type bodyLanding struct {
	fn, callee string
	at         token.Position
}

type flow struct {
	fset     *token.FileSet
	fns      map[string]*ast.FuncDecl // by name; a name two declare is ambiguous (nil)
	imports  map[string]bool          // the package names files import: never a variable
	memo     map[string]bool          // a walk's answer: does fn return the bytes
	busy     map[string]bool
	storedAt map[string]bool // where a store outside the call was recorded
	types    map[string]bool // the types the package declares
	// plainBodies are the request parameters whose Body is a plain reader in
	// the function being read (requestBodies).
	plainBodies map[*ast.Object]bool
	out         []bodyLanding
}

// bodyLandings lists every place in dir's package a request body's bytes
// land, other than a strict reader, a byte step or a byte check.
func bodyLandings(dir string) ([]bodyLanding, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	f := &flow{fset: token.NewFileSet(), fns: map[string]*ast.FuncDecl{}, imports: map[string]bool{}, memo: map[string]bool{}, busy: map[string]bool{}, types: map[string]bool{}}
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
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.TYPE {
				for _, sp := range g.Specs {
					if ts, ok := sp.(*ast.TypeSpec); ok {
						f.types[ts.Name.Name] = true
					}
				}
			}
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
		if id, ok := x.X.(*ast.Ident); ok && isPackage(id, f.imports) {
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
	buffers := byteBuffers(fn)
	// The request bodies that are plain readers in fn (plainReader): its own
	// request parameters' Body, where fn never sets it. Restored after, since
	// following a call analyses another function.
	saved := f.plainBodies
	f.plainBodies = requestBodies(fn)
	defer func() { f.plainBodies = saved }()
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
				case carries(x.Fun) && !passThrough[method] && f.fill(x, carries, buffers) == nil:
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
		if name == "_" || name == "err" || vars[name] || reqs[name] || writers[name] {
			return false
		}
		vars[name] = true
		for _, a := range alias[name] {
			mark(a)
		}
		return true
	}
	// What fn declares itself (its receiver, parameters and locals) can hold
	// the bytes; anything else they're stored into (the receiver's fields,
	// a package's variable) outlives the request, and is a landing.
	recv := map[string]bool{}
	if fn.Recv != nil {
		for _, field := range fn.Recv.List {
			for _, n := range field.Names {
				recv[n.Name] = true
			}
		}
	}
	local := func(id *ast.Ident) bool {
		return id.Obj != nil && id.Obj.Pos() >= fn.Pos() && id.Obj.Pos() < fn.End() && !recv[id.Name]
	}
	taint := func(e ast.Expr) bool {
		id := root(e)
		if id == nil || id.Name == "_" {
			return false
		}
		if !local(id) {
			f.stored(fn, e)
			return false
		}
		return mark(id.Name)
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
				case f.fill(x, carries, buffers) != nil:
					for _, target := range f.fill(x, carries, buffers) {
						changed = taint(target) || changed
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
			f.landing(fn, x, reqs, vars, buffers, carries)
		}
		return true
	})
	f.memo[key] = returns
	return returns
}

// landing records c, in fn, when it reads the bytes otherwise than by a
// strict reader, a step that passes them on or a check over them; a call to
// planque's own function is followed instead.
func (f *flow) landing(fn *ast.FuncDecl, c *ast.CallExpr, reqs, vars map[string]bool, buffers map[*ast.Object]bool, carries func(ast.Node) bool) {
	name, method := calleeName(c.Fun), methodName(c)
	at := func() { f.out = append(f.out, bodyLanding{fn.Name.Name, name, f.fset.Position(c.Pos())}) }
	if requestParsers[method] && refersTo(c.Fun, reqs) {
		at()
		return
	}
	if readerSteps[name] && anyCarries(c, carries) && !f.plainReaderArgs(c) {
		at() // a step that reads from a reader planque may have written (its own Read)
		return
	}
	if strictReaders[name] || strictReaders[method] || byteSteps[name] || byteChecks[name] || byteChecks["."+method] || f.fill(c, carries, buffers) != nil {
		return
	}
	if sel, ok := c.Fun.(*ast.SelectorExpr); ok && !passThrough[method] {
		if id, isID := sel.X.(*ast.Ident); !(isID && isPackage(id, f.imports)) && carries(sel.X) {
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

// isPackage says id names an imported package: a name the file imports that
// declares nothing local.
func isPackage(id *ast.Ident, imports map[string]bool) bool {
	return id.Obj == nil && imports[id.Name]
}

// byteBuffers are fn's variables (by declaration, never by name) that are
// byte buffers by how they're made:
// a bytes.Buffer or strings.Builder (its value, its address, new, or
// bytes.NewBuffer), or a []byte (make, a conversion, its type).
func byteBuffers(fn *ast.FuncDecl) map[*ast.Object]bool {
	isBufferType := func(t ast.Expr) bool {
		if star, ok := t.(*ast.StarExpr); ok {
			t = star.X
		}
		switch x := t.(type) {
		case *ast.SelectorExpr:
			id, ok := x.X.(*ast.Ident)
			return ok && (id.Name == "bytes" && x.Sel.Name == "Buffer" || id.Name == "strings" && x.Sel.Name == "Builder")
		case *ast.ArrayType:
			id, ok := x.Elt.(*ast.Ident)
			return ok && x.Len == nil && id.Name == "byte"
		}
		return false
	}
	isBufferValue := func(e ast.Expr) bool {
		if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
			e = u.X
		}
		switch x := e.(type) {
		case *ast.CompositeLit:
			return isBufferType(x.Type)
		case *ast.CallExpr:
			switch name := calleeName(x.Fun); name {
			case "bytes.NewBuffer", "bytes.NewBufferString", "[]conversion":
				return true
			case "new", "make":
				return len(x.Args) > 0 && isBufferType(x.Args[0])
			}
		}
		return false
	}
	out := map[*ast.Object]bool{}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.ValueSpec:
			for i, id := range x.Names {
				if x.Type != nil && isBufferType(x.Type) || i < len(x.Values) && isBufferValue(x.Values[i]) {
					if id.Obj != nil {
						out[id.Obj] = true
					}
				}
			}
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i, l := range x.Lhs {
					if id, ok := l.(*ast.Ident); ok && isBufferValue(x.Rhs[i]) {
						if id.Obj != nil {
							out[id.Obj] = true
						}
					}
				}
			}
		}
		return true
	})
	return out
}

// fill is what call c fills with the bytes, when it is a fill into a byte
// buffer: copy(dst, b); io.ReadFull or io.ReadAtLeast from them into a []byte;
// io.Copy or io.CopyN from them into a buffer or io.Discard; a reader's
// Read(p) from them; a buffer's Write, WriteString or ReadFrom of them. Nil
// otherwise: a call that hands the bytes to anything else (another type's
// Write, binary.Read) is judged as a landing, or followed when it's planque's.
func (f *flow) fill(c *ast.CallExpr, carries func(ast.Node) bool, buffers map[*ast.Object]bool) []ast.Expr {
	isBuffer := func(e ast.Expr) bool {
		if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
			e = u.X
		}
		if sel, ok := e.(*ast.SelectorExpr); ok && calleeName(sel) == "io.Discard" {
			return true
		}
		id := root(e)
		return id != nil && id.Obj != nil && buffers[id.Obj]
	}
	argCarries := func(i int) bool { return i < len(c.Args) && carries(c.Args[i]) }
	if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "copy" && argCarries(1) {
		return []ast.Expr{c.Args[0]}
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	if pkg, ok := sel.X.(*ast.Ident); ok && isPackage(pkg, f.imports) {
		switch calleeName(sel) {
		case "io.ReadFull", "io.ReadAtLeast":
			if argCarries(0) && len(c.Args) > 1 && f.plainReader(c.Args[0]) {
				return []ast.Expr{c.Args[1]}
			}
		case "io.Copy", "io.CopyN":
			if argCarries(1) && isBuffer(c.Args[0]) && f.plainReader(c.Args[1]) {
				if sel, ok := c.Args[0].(*ast.SelectorExpr); ok && calleeName(sel) == "io.Discard" {
					return []ast.Expr{} // a fill that keeps nothing
				}
				return []ast.Expr{c.Args[0]}
			}
		}
		return nil
	}
	switch sel.Sel.Name {
	case "Read":
		if carries(sel.X) && len(c.Args) > 0 && f.plainReader(sel.X) {
			return []ast.Expr{c.Args[0]}
		}
	case "Write", "WriteString":
		if isBuffer(sel.X) && argCarries(0) {
			return []ast.Expr{sel.X}
		}
	case "ReadFrom":
		// A reader's bytes, as io.Copy's: a fill only from a plain one.
		if isBuffer(sel.X) && argCarries(0) && f.plainReader(c.Args[0]) {
			return []ast.Expr{sel.X}
		}
	}
	return nil
}

// stored records a write of the bytes somewhere that outlives fn's call (a
// receiver's field, a package's variable): a landing, since what reads them
// there can't be followed.
func (f *flow) stored(fn *ast.FuncDecl, e ast.Expr) {
	at := f.fset.Position(e.Pos())
	key := fn.Name.Name + "@" + at.String()
	if f.storedAt[key] {
		return
	}
	if f.storedAt == nil {
		f.storedAt = map[string]bool{}
	}
	f.storedAt[key] = true
	f.out = append(f.out, bodyLanding{fn.Name.Name, "stored outside the call", at})
}

// ownTyped says e is a value of a type this package declares (a composite
// literal of it, its address, new of it, or a variable bound to one): its Read
// or Write is planque's own code, which may read the bytes otherwise, so a
// call on it is never taken as a fill.
func (f *flow) ownTyped(e ast.Expr) bool {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
			continue
		case *ast.UnaryExpr:
			e = x.X
			continue
		case *ast.CompositeLit:
			id, ok := x.Type.(*ast.Ident)
			return ok && f.types[id.Name]
		case *ast.CallExpr:
			if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "new" && len(x.Args) == 1 {
				t, ok := x.Args[0].(*ast.Ident)
				return ok && f.types[t.Name]
			}
			return false
		case *ast.Ident:
			if x.Obj == nil {
				return false
			}
			switch d := x.Obj.Decl.(type) {
			case *ast.AssignStmt:
				for i, l := range d.Lhs {
					if id, ok := l.(*ast.Ident); ok && id.Obj == x.Obj && i < len(d.Rhs) && len(d.Rhs) == len(d.Lhs) {
						return f.ownTyped(d.Rhs[i])
					}
				}
			case *ast.ValueSpec:
				if t, ok := d.Type.(*ast.Ident); ok && f.types[t.Name] {
					return true
				}
				if st, ok := d.Type.(*ast.StarExpr); ok {
					if t, ok := st.X.(*ast.Ident); ok && f.types[t.Name] {
						return true
					}
				}
				for i, n := range d.Names {
					if n.Obj == x.Obj && i < len(d.Values) {
						return f.ownTyped(d.Values[i])
					}
				}
			}
			return false
		}
		return false
	}
}

// readerSteps read from, or wrap, a reader: what they carry is what the
// reader gives, so they pass the bytes on only from a plain reader.
var readerSteps = map[string]bool{"io.ReadAll": true, "io.LimitReader": true, "http.MaxBytesReader": true, "io.NopCloser": true, "io.TeeReader": true}

// plainReader says e is positively a plain reader of a request's bytes: a
// request's Body, a wrapper that passes it on unchanged (io.LimitReader,
// http.MaxBytesReader, io.NopCloser, bytes.NewReader, strings.NewReader,
// bytes.NewBuffer), or a variable bound to one, by its declaration. Anything
// else (planque's own type, a call to planque's own function, a parameter
// whose reader isn't known here) isn't: a call reading from it is a landing,
// never a fill.
func (f *flow) plainReader(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return f.plainReader(x.X)
	case *ast.SelectorExpr:
		// A request's Body: the handler's own request parameter, by its
		// declaration, never a field that has the name, nor a Body fn sets.
		id, ok := x.X.(*ast.Ident)
		return ok && x.Sel.Name == "Body" && id.Obj != nil && f.plainBodies[id.Obj]
	case *ast.CallExpr:
		switch calleeName(x.Fun) {
		case "io.LimitReader", "io.NopCloser", "io.TeeReader":
			return len(x.Args) > 0 && f.plainReader(x.Args[0])
		case "http.MaxBytesReader":
			return len(x.Args) > 1 && f.plainReader(x.Args[1])
		case "bytes.NewReader", "strings.NewReader", "bytes.NewBuffer", "bytes.NewBufferString":
			return true // a reader over bytes already in hand
		}
		return false
	case *ast.Ident:
		if x.Obj == nil {
			return false
		}
		switch d := x.Obj.Decl.(type) {
		case *ast.AssignStmt:
			if len(d.Lhs) == len(d.Rhs) {
				for i, l := range d.Lhs {
					if id, ok := l.(*ast.Ident); ok && id.Obj == x.Obj {
						return f.plainReader(d.Rhs[i])
					}
				}
			}
		case *ast.ValueSpec:
			for i, n := range d.Names {
				if n.Obj == x.Obj && i < len(d.Values) {
					return f.plainReader(d.Values[i])
				}
			}
		}
		return false
	}
	return false
}

// plainReaderArgs says each argument of a reader step that carries the bytes
// is a plain reader (or the bytes themselves, for bytes.NewReader's kind).
func (f *flow) plainReaderArgs(c *ast.CallExpr) bool {
	switch calleeName(c.Fun) {
	case "http.MaxBytesReader":
		return len(c.Args) > 1 && f.plainReader(c.Args[1])
	}
	return len(c.Args) > 0 && f.plainReader(c.Args[0])
}

// requestBodies are fn's *http.Request parameters, and those of the function
// literals in it, by declaration, whose Body
// fn never sets: r.Body = io.NopCloser(ownReader{r.Body}) makes it planque's
// own reader from then on, which may decode, so it's never a plain one.
func requestBodies(fn *ast.FuncDecl) map[*ast.Object]bool {
	out := map[*ast.Object]bool{}
	params := func(ft *ast.FuncType) {
		for _, p := range ft.Params.List {
			star, ok := p.Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			if sel, ok := star.X.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Request" {
				continue
			}
			for _, n := range p.Names {
				if n.Obj != nil {
					out[n.Obj] = true
				}
			}
		}
	}
	params(fn.Type)
	if fn.Body == nil {
		return out
	}
	// A handler written as a function literal inside fn has its own request.
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			params(lit.Type)
		}
		return true
	})
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		a, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for _, l := range a.Lhs {
			if sel, ok := l.(*ast.SelectorExpr); ok && sel.Sel.Name == "Body" {
				if id, ok := sel.X.(*ast.Ident); ok && id.Obj != nil {
					delete(out, id.Obj)
				}
			}
		}
		return true
	})
	return out
}

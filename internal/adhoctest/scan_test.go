// Package adhoctest finds the shapes of an ad hoc decision in this module's Go: what the assistant's rules should say,
// decided in code instead. It holds only tests: its ratchet runs under the plain go test ./..., over every non-test
// Go package of the repository (not testdata, vendor, generated files or itself).
//
// The shapes, read from the syntax tree of the non-test, hand-written code:
//
//	test   a string test on an atom or a word: strings.HasPrefix, Contains, Cut… or == / != with a non-empty string
//	list   a word list (a literal with three or more strings, or a map of three or more bools or numbers keyed by
//	       strings) or a regexp, over the program's own names
//	words  a word list, regexp or string test over what a person or the assistant said (transcripts, replies, the model's text).
//	       The assistant is multilingual: English words in Go break German and Romanian. Told by names, as syntax has no more to
//	       go by; when unsure, words
//	limit  a duration or a count that decides: a number times a time unit, a comparison with a number or a unit-less
//	       named constant past 1, a repeat counted past 1 (for range 4)
//	switch a switch whose cases are names (literals, or named constants of a string or int type)
//	edit   text appended to or cut from a sentence: a literal joined to, or replaced in, a line, a text or a sentence
//
// A site is keyed by its file, its function, its shape and its expression, never its line, so code that moves keeps
// its entry and only changed code is a new site.
package adhoctest

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Scan reads every package of the tree under root but skip, and returns every site, in path and line order.
func Scan(root, skip string) ([]Site, error) {
	x, err := newIndex(root, skip)
	if err != nil {
		return nil, err
	}
	var out []Site
	for _, sf := range x.files {
		out = append(out, scanFile(x, sf)...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Line < out[j].Line
	})
	return out, nil
}

// scanTree: this repository's sites
func scanTree() ([]Site, error) { return Scan("../..", "internal/adhoctest") }

// Site is one place of one shape.
type Site struct {
	Path, Func, Shape, Expr string
	Line                    int
}

// Key is how the allow-list names a site: no line.
func (s Site) Key() string { return s.Path + " | " + s.Func + " | " + s.Shape + " | " + s.Expr }

var strTests = map[string]bool{"HasPrefix": true, "HasSuffix": true, "Contains": true, "ContainsAny": true,
	"TrimPrefix": true, "TrimSuffix": true, "Cut": true, "CutPrefix": true, "CutSuffix": true, "Index": true,
	"EqualFold": true, "Count": true, "TrimRight": true, "TrimLeft": true, "Trim": true, "Replace": true,
	"ReplaceAll": true, "Split": true, "SplitN": true, "LastIndex": true}

var timeUnits = map[string]bool{"Nanosecond": true, "Microsecond": true, "Millisecond": true, "Second": true,
	"Minute": true, "Hour": true}

// sentence: a name that holds words said or to be said
var sentence = regexp.MustCompile(`(?i)(^|[a-z])(line|lines|text|texts|sentence|words|said|doc|note|reply|answer|why)$`)

func scanFile(x *index, sf *sourceFile) []Site {
	fset, f, path := x.fset, sf.f, sf.path
	var out []Site
	fn := "-"
	var taint map[string]bool
	add := func(n ast.Node, shape string) {
		out = append(out, Site{Path: path, Func: fn, Shape: shape, Expr: src(fset, n), Line: fset.Position(n.Pos()).Line})
	}
	parents := parentsOf(f)
	// a node already counted under a wider shape (a test inside a sentence edit) is not counted twice
	done := map[ast.Node]bool{}
	var visit func(n ast.Node) bool
	visit = func(n ast.Node) bool {
		if n == nil || done[n] {
			return false
		}
		switch v := n.(type) {
		case *ast.FuncDecl:
			fn = funcName(v)
			taint = taintOf(v)
			if v.Body != nil {
				ast.Inspect(v.Body, visit)
			}
			fn, taint = "-", nil
			return false
		case *ast.CallExpr:
			pkg, name := callee(v)
			// wordy: a string operation whose literal is language, applied to what a person or the assistant said
			wordy := func(shape string) string {
				subject, lits := operands(v.Args)
				if subject != nil && (anyPhrase(lits) || anyNatural(lits) && speechClass(subject, taint) >= unsure) {
					return "words"
				}
				return shape
			}
			switch {
			case pkg == "regexp" && (name == "MustCompile" || name == "Compile" || name == "MatchString"):
				add(v, x.regexpShape(sf, v, name, parents, taint))
			case pkg == "strings" && strTests[name] && hasWordLit(v.Args):
				if len(v.Args) > 0 && sentence.MatchString(lastName(v.Args[0])) &&
					(name == "ReplaceAll" || name == "Replace" || name == "TrimSuffix" || name == "TrimRight" || name == "TrimPrefix" || name == "Cut") {
					add(v, wordy("edit"))
				} else {
					add(v, wordy("test"))
				}
			case pkg == "slices" && name == "Contains" && hasWordLit(v.Args):
				add(v, wordy("test"))
			case pkg == "time" && name == "Duration" && len(v.Args) == 1 && isNum(v.Args[0]):
				add(v, "limit")
			}
		case *ast.BinaryExpr:
			switch v.Op {
			case token.EQL, token.NEQ:
				if isWord(v.X) || isWord(v.Y) {
					lit, other := v.X, v.Y
					if !isWord(lit) {
						lit, other = v.Y, v.X
					}
					if l := []ast.Expr{lit}; anyPhrase(l) || anyNatural(l) && speechClass(other, taint) >= unsure {
						add(v, "words")
					} else {
						add(v, "test")
					}
				} else if (bigNum(v.X) || bigNum(v.Y) || x.namedNum(sf, v.X) || x.namedNum(sf, v.Y)) && !isLen(v.X) && !isLen(v.Y) {
					add(v, "limit") // not len(x) == 3: an atom's arity is how it is read, not a decision
				}
			case token.LSS, token.GTR, token.LEQ, token.GEQ:
				if bigNum(v.X) || bigNum(v.Y) || x.namedNum(sf, v.X) || x.namedNum(sf, v.Y) {
					add(v, "limit")
				}
			case token.MUL:
				if isNum(v.X) && timeUnit(v.Y) || isNum(v.Y) && timeUnit(v.X) {
					add(v, "limit")
					return false
				}
			case token.ADD:
				if isWord(v.X) && sentence.MatchString(lastName(v.Y)) || isWord(v.Y) && sentence.MatchString(lastName(v.X)) {
					add(v, "edit")
					markAll(v, done)
					return false
				}
			}
		case *ast.AssignStmt:
			if v.Tok == token.ADD_ASSIGN && len(v.Lhs) == 1 && sentence.MatchString(lastName(v.Lhs[0])) && containsWord(v.Rhs[0]) {
				add(v, "edit")
				markAll(v, done)
				return false
			}
		case *ast.CompositeLit:
			if keys, ok := x.scoreMap(sf, v); ok {
				add(v, x.listShape(sf, v, keys, parents, taint))
				return true // a duration among the values is still its own limit
			}
			if words(v) >= 3 {
				add(v, x.listShape(sf, v, values(v), parents, taint))
				return false
			}
		case *ast.RangeStmt:
			if isNum(v.X) && bigNum(v.X) || x.namedNum(sf, v.X) {
				out = append(out, Site{Path: path, Func: fn, Shape: "limit", Expr: "for range " + src(fset, v.X), Line: fset.Position(v.Pos()).Line})
			}
		case *ast.SwitchStmt:
			named, strs := x.caseConsts(sf, v)
			if caseWords(v.Body) || named {
				shape := "switch"
				if v.Tag != nil && speechClass(v.Tag, taint) >= unsure && (anyNatural(caseExprs(v.Body)) || anyNaturalText(strs)) {
					shape = "words"
				}
				add(&ast.SwitchStmt{Switch: v.Switch, Tag: v.Tag, Body: &ast.BlockStmt{}}, shape)
			}
		}
		return true
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			visit(d)
		case *ast.GenDecl:
			fn = "-"
			ast.Inspect(d, visit)
		}
	}
	return out
}

func markAll(n ast.Node, done map[ast.Node]bool) {
	ast.Inspect(n, func(m ast.Node) bool {
		if m != nil {
			done[m] = true
		}
		return true
	})
}

func funcName(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return d.Name.Name
	}
	t := d.Recv.List[0].Type
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	if ix, ok := t.(*ast.IndexExpr); ok {
		t = ix.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + d.Name.Name
	}
	return d.Name.Name
}

func callee(c *ast.CallExpr) (pkg, name string) {
	if s, ok := c.Fun.(*ast.SelectorExpr); ok {
		if id, ok := s.X.(*ast.Ident); ok {
			return id.Name, s.Sel.Name
		}
	}
	return "", ""
}

// lastName: the name an expression ends in (k.loop.text → text), "" none
func lastName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.IndexExpr:
		return lastName(x.X)
	case *ast.CallExpr:
		return lastName(x.Fun)
	}
	return ""
}

// isWord: a string literal with a letter in it (not "", " ", ", ", "\n")
func isWord(e ast.Expr) bool {
	b, ok := e.(*ast.BasicLit)
	if !ok || b.Kind != token.STRING {
		return false
	}
	s, err := strconv.Unquote(b.Value)
	return err == nil && strings.ContainsFunc(s, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' })
}

func hasWordLit(args []ast.Expr) bool {
	for _, a := range args {
		if isWord(a) {
			return true
		}
	}
	return false
}

func containsWord(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if x, ok := n.(ast.Expr); ok && isWord(x) {
			found = true
		}
		return !found
	})
	return found
}

func isNum(e ast.Expr) bool {
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.SUB {
		e = u.X
	}
	b, ok := e.(*ast.BasicLit)
	return ok && (b.Kind == token.INT || b.Kind == token.FLOAT)
}

// bigNum: a number literal other than 0, 1 and -1 (an empty or a first: never a decision)
func bigNum(e ast.Expr) bool {
	if !isNum(e) {
		return false
	}
	if u, ok := e.(*ast.UnaryExpr); ok {
		e = u.X
	}
	v, err := strconv.ParseFloat(e.(*ast.BasicLit).Value, 64)
	return err != nil || v != 0 && v != 1
}

func isLen(e ast.Expr) bool {
	c, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := c.Fun.(*ast.Ident)
	return ok && id.Name == "len"
}

func timeUnit(e ast.Expr) bool {
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := s.X.(*ast.Ident)
	return ok && id.Name == "time" && timeUnits[s.Sel.Name]
}

// words: the string literals with a letter among a composite literal's values, nested ones apart. Keys alone are
// field names (a log's or a result's payload), not words: a table of words has words for values.
func words(c *ast.CompositeLit) int {
	n := 0
	for _, e := range c.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			e = kv.Value
		}
		if isWord(e) {
			n++
		}
	}
	return n
}

func caseWords(b *ast.BlockStmt) bool {
	for _, s := range b.List {
		if cc, ok := s.(*ast.CaseClause); ok {
			for _, e := range cc.List {
				if isWord(e) {
					return true
				}
			}
		}
	}
	return false
}

var space = regexp.MustCompile(`\s+`)

// src: the expression as written, on one line, at most 160 bytes (a switch: its head)
func src(fset *token.FileSet, n ast.Node) string {
	var b strings.Builder
	if s, ok := n.(*ast.SwitchStmt); ok {
		b.WriteString("switch ")
		if s.Tag != nil {
			printer.Fprint(&b, fset, s.Tag)
		}
	} else {
		printer.Fprint(&b, fset, n)
	}
	t := space.ReplaceAllString(b.String(), " ")
	t = strings.ReplaceAll(t, " | ", " ¦ ") // the key's separator stays the key's
	if r := []rune(t); len(r) > 160 {
		t = string(r[:160]) + "…"
	}
	return t
}

// index is what the shapes need of the whole tree: its files, each package's named constants and types, and what each
// name of a word list or a regular expression is applied to.
type index struct {
	fset   *token.FileSet
	files  []*sourceFile
	consts map[string]map[string]*constant // by package directory, then name
	types  map[string]map[string]string    // a named type's underlying basic type
	uses   map[string]map[string][]int     // what a list or regexp of that name is applied to: speech classes
}

type sourceFile struct {
	path, dir string
	f         *ast.File
	imports   map[string]string // the name in this file -> the directory in the tree ("" : outside the tree)
}

// constant: a named constant, evaluated as far as syntax allows
type constant struct {
	dir   string
	expr  ast.Expr
	typ   string // its declared or converted type, "" untyped
	iota  bool
	file  *sourceFile
	done  bool
	kind  string // "string", "int", "float", "" unknown
	text  string
	num   float64
	timed bool // carries a time unit
}

// ownRepository: the folder is a repository of its own (it holds .git), such as another repository that CI checks out
// inside this one (deps/...): its code is that repository's, judged by its own list, never by this one's.
func ownRepository(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// newIndex parses every non-test, hand-written Go file under root (not testdata, vendor, hidden or skipped folders).
func newIndex(root, skip string) (*index, error) {
	x := &index{fset: token.NewFileSet()}
	modules := map[string]string{} // module path -> directory
	var paths []string
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			n := e.Name()
			if rel != "." && (n == "testdata" || n == "vendor" || rel == skip || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") || ownRepository(p)) {
				return filepath.SkipDir
			}
			return nil
		}
		if e.Name() == "go.mod" {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, l := range strings.Split(string(b), "\n") {
				if m, ok := strings.CutPrefix(l, "module "); ok {
					modules[strings.Trim(strings.TrimSpace(m), `"`)] = filepath.ToSlash(filepath.Dir(rel))
				}
			}
		}
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			paths = append(paths, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, rel := range paths {
		f, err := parser.ParseFile(x.fset, filepath.Join(root, rel), nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		if ast.IsGenerated(f) {
			continue
		}
		x.add(rel, f, modules)
	}
	x.collectUses()
	return x, nil
}

func (x *index) add(rel string, f *ast.File, modules map[string]string) {
	if x.consts == nil {
		x.consts, x.types = map[string]map[string]*constant{}, map[string]map[string]string{}
	}
	sf := &sourceFile{path: rel, dir: filepath.ToSlash(filepath.Dir(rel)), f: f, imports: map[string]string{}}
	x.files = append(x.files, sf)
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		parts := strings.Split(p, "/")
		name := parts[len(parts)-1]
		if len(parts) > 1 && versioned.MatchString(name) {
			name = parts[len(parts)-2]
		}
		if im.Name != nil {
			name = im.Name.Name
		}
		sf.imports[name] = ""
		for m, d := range modules {
			if p == m || strings.HasPrefix(p, m+"/") {
				sf.imports[name] = filepath.ToSlash(filepath.Join(d, strings.TrimPrefix(p, m)))
			}
		}
	}
	if x.consts[sf.dir] == nil {
		x.consts[sf.dir], x.types[sf.dir] = map[string]*constant{}, map[string]string{}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		d, ok := n.(*ast.GenDecl)
		if !ok {
			return true
		}
		var typ ast.Expr
		var vals []ast.Expr
		iota := false
		for _, s := range d.Specs {
			switch s := s.(type) {
			case *ast.TypeSpec:
				if id, ok := s.Type.(*ast.Ident); ok {
					x.types[sf.dir][s.Name.Name] = id.Name
				}
			case *ast.ValueSpec:
				if d.Tok != token.CONST {
					continue
				}
				if len(s.Values) > 0 { // else the line above, repeated (with iota)
					typ, vals = s.Type, s.Values
					iota = false
					for _, v := range vals {
						ast.Inspect(v, func(m ast.Node) bool {
							if id, ok := m.(*ast.Ident); ok && id.Name == "iota" {
								iota = true
							}
							return true
						})
					}
				}
				for i, name := range s.Names {
					if i < len(vals) {
						c := &constant{dir: sf.dir, expr: vals[i], iota: iota, file: sf}
						if typ != nil {
							c.typ = typeName(typ)
						}
						x.consts[sf.dir][name.Name] = c
					}
				}
			}
		}
		return true
	})
}

var versioned = regexp.MustCompile(`^v\d+$`)

func typeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.SelectorExpr:
		return lastName(t.X) + "." + t.Sel.Name
	}
	return "?"
}

// resolve: the constant an expression names (nil: none in the tree); foreign: it is a name of a package outside it
func (x *index) resolve(sf *sourceFile, e ast.Expr) (c *constant, foreign string) {
	switch v := e.(type) {
	case *ast.Ident:
		if v.Obj != nil && v.Obj.Kind != ast.Con {
			return nil, ""
		}
		c = x.consts[sf.dir][v.Name]
	case *ast.SelectorExpr:
		id, ok := v.X.(*ast.Ident)
		if !ok || id.Obj != nil {
			return nil, ""
		}
		dir, imported := sf.imports[id.Name]
		if !imported {
			return nil, ""
		}
		if dir == "" {
			return nil, v.Sel.Name
		}
		c = x.consts[dir][v.Sel.Name]
	}
	if c != nil {
		x.eval(c)
	}
	return c, ""
}

func (x *index) eval(c *constant) {
	if c.done {
		return
	}
	c.done = true                                               // a cycle stays unknown
	named := func(e ast.Expr) (string, string, float64, bool) { // another constant
		o, _ := x.resolve(c.file, e)
		if o == nil {
			return "", "", 0, false
		}
		if c.typ == "" {
			c.typ = o.typ
		}
		return o.kind, o.text, o.num, o.timed
	}
	var ev func(e ast.Expr) (kind, text string, num float64, timed bool)
	ev = func(e ast.Expr) (string, string, float64, bool) {
		switch v := e.(type) {
		case *ast.BasicLit:
			switch v.Kind {
			case token.STRING:
				s, _ := strconv.Unquote(v.Value)
				return "string", s, 0, false
			case token.INT:
				n, err := strconv.ParseInt(v.Value, 0, 64)
				if err != nil {
					return "", "", 0, false
				}
				return "int", "", float64(n), false
			case token.FLOAT:
				n, _ := strconv.ParseFloat(v.Value, 64)
				return "float", "", n, false
			}
		case *ast.ParenExpr:
			return ev(v.X)
		case *ast.UnaryExpr:
			k, s, n, t := ev(v.X)
			if v.Op == token.SUB {
				n = -n
			}
			return k, s, n, t
		case *ast.CallExpr: // a conversion
			if len(v.Args) == 1 {
				if c.typ == "" {
					c.typ = typeName(v.Fun)
				}
				return ev(v.Args[0])
			}
		case *ast.BinaryExpr:
			k, s, a, t := ev(v.X)
			k2, s2, b, t2 := ev(v.Y)
			if k == "" || k2 == "" {
				return "", "", 0, t || t2
			}
			if k2 == "float" {
				k = k2
			}
			switch v.Op {
			case token.ADD:
				return k, s + s2, a + b, t || t2
			case token.SUB:
				return k, "", a - b, t || t2
			case token.MUL:
				return k, "", a * b, t || t2
			case token.QUO:
				if b != 0 {
					return k, "", a / b, t || t2
				}
			case token.SHL:
				return k, "", a * float64(uint64(1)<<uint(b)), t || t2
			}
			return "", "", 0, t || t2
		case *ast.SelectorExpr:
			if timeUnit(v) {
				return "int", "", 1, true
			}
			return named(v)
		case *ast.Ident:
			return named(v)
		}
		return "", "", 0, false
	}
	c.kind, c.text, c.num, c.timed = ev(c.expr)
	if c.iota && c.kind == "" {
		c.kind = "int"
	}
}

var numeric = map[string]bool{"int": true, "int8": true, "int16": true, "int32": true, "int64": true, "uint": true,
	"uint8": true, "uint16": true, "uint32": true, "uint64": true, "float32": true, "float64": true, "byte": true,
	"rune": true}

// namedNum: a named constant past 1, untyped or of a plain number type (no unit, no enum)
func (x *index) namedNum(sf *sourceFile, e ast.Expr) bool {
	c, _ := x.resolve(sf, e)
	return c != nil && !c.iota && !c.timed && (c.kind == "int" || c.kind == "float") && (c.typ == "" || numeric[c.typ]) &&
		c.num != 0 && c.num != 1 && c.num != -1
}

// caseConsts: whether a switch's cases are named constants of a string or an int type, and the strings they stand for.
// A name of a package outside the tree counts unless it names an error (io.EOF, ErrX): syntax cannot tell its type.
func (x *index) caseConsts(sf *sourceFile, s *ast.SwitchStmt) (named bool, strs []string) {
	if s.Tag == nil {
		return false, nil
	}
	for _, e := range caseExprs(s.Body) {
		c, foreign := x.resolve(sf, e)
		switch {
		case c != nil && (c.kind == "string" || c.kind == "int"):
			named = true
			// a constant of a type declared here (type reason string) is a code of ours, whatever its text reads like:
			// the switch tells our own values apart, it holds no one's words against them
			if c.kind == "string" && (c.typ == "" || c.typ == "string") {
				strs = append(strs, c.text)
			}
		case foreign != "" && foreign != "EOF" && !strings.HasPrefix(foreign, "Err"):
			named = true
		}
	}
	return named, strs
}

func caseExprs(b *ast.BlockStmt) (out []ast.Expr) {
	for _, s := range b.List {
		if cc, ok := s.(*ast.CaseClause); ok {
			out = append(out, cc.List...)
		}
	}
	return out
}

// scoreMap: a map literal of three or more entries keyed by strings whose values are bools or numbers; its keys
func (x *index) scoreMap(sf *sourceFile, c *ast.CompositeLit) (keys []ast.Expr, ok bool) {
	m, ok := c.Type.(*ast.MapType)
	if !ok || len(c.Elts) < 3 {
		return nil, false
	}
	basic := func(e ast.Expr) string {
		n := typeName(e)
		if u := x.types[sf.dir][n]; u != "" {
			return u
		}
		return n
	}
	if v := basic(m.Value); basic(m.Key) != "string" || v != "bool" && !numeric[v] && v != "time.Duration" {
		return nil, false
	}
	for _, e := range c.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return nil, false
		}
		k := kv.Key
		if o, _ := x.resolve(sf, k); o != nil && o.kind == "string" {
			k = &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(o.text)}
		}
		keys = append(keys, k)
	}
	return keys, true
}

func values(c *ast.CompositeLit) (out []ast.Expr) {
	for _, e := range c.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			e = kv.Value
		}
		out = append(out, e)
	}
	return out
}

// The class "words": a word list or a regular expression over what a person or the assistant said. Syntax has no types and no
// data flow, so it goes by names: what the literal is applied to. When unsure, words.

const (
	mechanic = iota // applied to a name of the program's own (a kind, a status, a path)
	unsure          // a name that says nothing
	speech          // a line, a text, a transcript, a reply
)

var speechNames = nameSet("line lines text texts sentence sentences word words said say saying doc note notes reply replies answer answers why transcript transcription heard utterance speech phrase ask asked asks message msg prompt content query spoken")
var vagueNames = nameSet("s str low lower lc norm clean tok token")

// mechanicNames: what a list or a regexp may be applied to and still not be words
var mechanicNames = nameSet("name names id ids key keys kind type status pred path paths url uri action mode tag cmd arg args env ext host op code header field method scheme version mime state edge reason level role scope source src dir file filename addr port slot class deed rel relation event ev unit effects tool tools member provider plugin device room tier lang")

func nameSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

var camel = regexp.MustCompile(`[A-Z]?[a-z]+$|[A-Z]+$`)

// tail: the last word of a name (herReply -> reply)
func tail(name string) string {
	return strings.ToLower(camel.FindString(strings.TrimRight(name, "_0123456789")))
}

// speechClass: how likely an expression holds what was said; taint names the function's locals made from such text
func speechClass(e ast.Expr, taint map[string]bool) int {
	named := func(n string) int {
		switch t := tail(n); {
		case speechNames[t]:
			return speech
		case vagueNames[t]:
			return unsure
		}
		return mechanic
	}
	switch v := e.(type) {
	case *ast.Ident:
		if taint[v.Name] {
			return speech
		}
		return named(v.Name)
	case *ast.SelectorExpr:
		return named(v.Sel.Name)
	case *ast.IndexExpr:
		return speechClass(v.X, taint)
	case *ast.SliceExpr:
		return speechClass(v.X, taint)
	case *ast.ParenExpr:
		return speechClass(v.X, taint)
	case *ast.StarExpr:
		return speechClass(v.X, taint)
	case *ast.BinaryExpr:
		return max(speechClass(v.X, taint), speechClass(v.Y, taint))
	case *ast.CallExpr:
		pkg, name := callee(v)
		if name == "" {
			name = lastName(v.Fun)
		}
		if name == "len" {
			return mechanic
		}
		// a string made from its argument: strings.ToLower(text), string(b), fold(line)
		if pkg == "strings" || name == "string" || through.MatchString(name) {
			out := mechanic
			for _, a := range v.Args {
				out = max(out, speechClass(a, taint))
			}
			return out
		}
		return named(name)
	}
	return mechanic
}

var through = regexp.MustCompile(`(?i)^(lower|fold|norm|clean|trim|fields)`)

// mayBeSaid: like speechClass, for a list or a regexp, where only a name of the program's own clears it
func mayBeSaid(e ast.Expr, taint map[string]bool) int {
	c := speechClass(e, taint)
	if c == mechanic && !mechanicNames[tail(lastName(e))] {
		return unsure
	}
	return c
}

// taintOf: the locals of a function assigned or ranged from speech
func taintOf(d *ast.FuncDecl) map[string]bool {
	t := map[string]bool{}
	mark := func(lhs ast.Expr) {
		if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" && id.Name != "ok" && id.Name != "err" {
			t[id.Name] = true
		}
	}
	for range 2 {
		ast.Inspect(d, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.AssignStmt:
				for i, r := range v.Rhs {
					if speechClass(r, t) == speech && i < len(v.Lhs) {
						mark(v.Lhs[i])
					}
				}
			case *ast.RangeStmt:
				if v.Value != nil && speechClass(v.X, t) == speech {
					mark(v.Value)
				}
			}
			return true
		})
	}
	return t
}

// operands: a string test's subject (its first argument that is not a literal) and its literals
func operands(args []ast.Expr) (subject ast.Expr, lits []ast.Expr) {
	for _, a := range args {
		if b, ok := a.(*ast.BasicLit); ok {
			lits = append(lits, b)
		} else if c, ok := a.(*ast.CompositeLit); ok {
			lits = append(lits, values(c)...)
		} else if subject == nil {
			subject = a
		}
	}
	return subject, lits
}

// phrase: words of a sentence (a lower-case word with a space after it, or an apostrophe): held against anything, it
// is language, whatever the name says
var phrase = regexp.MustCompile(`(^|\s)\p{Ll}+ |\p{L}'\p{Ll}`)

func anyPhrase(es []ast.Expr) bool {
	return slices.ContainsFunc(es, func(e ast.Expr) bool {
		b, ok := e.(*ast.BasicLit)
		if !ok || b.Kind != token.STRING {
			return false
		}
		s, err := strconv.Unquote(b.Value)
		return err == nil && natural(s) && phrase.MatchString(s)
	})
}

var codeLike = regexp.MustCompile(`[_/\\={}<>()\[\]]|://|\w\.\w|^[\w.-]+:\s*$`)

// natural: a literal that reads as language, not as a piece of a format or an identifier
func natural(s string) bool {
	return strings.ContainsFunc(s, unicode.IsLetter) && !codeLike.MatchString(s)
}

func naturals(es []ast.Expr) (n int) {
	for _, e := range es {
		if b, ok := e.(*ast.BasicLit); ok && b.Kind == token.STRING {
			if s, err := strconv.Unquote(b.Value); err == nil && natural(s) && letters.MatchString(s) {
				n++
			}
		}
	}
	return n
}

var letters = regexp.MustCompile(`\p{L}{2}`) // one letter alone is no word of a list

func anyNatural(es []ast.Expr) bool {
	return slices.ContainsFunc(es, func(e ast.Expr) bool {
		b, ok := e.(*ast.BasicLit)
		if !ok || b.Kind != token.STRING {
			return false
		}
		s, err := strconv.Unquote(b.Value)
		return err == nil && natural(s)
	})
}

func anyNaturalText(s []string) bool { return slices.ContainsFunc(s, natural) }

var reSyntax = regexp.MustCompile(`\\[pP]\{\w+\}|\\x\{[0-9a-fA-F]+\}|\\.|\[(\\.|[^\]\\])*\]|\(\?P?<\w+>|\(\?[a-zA-Z-]+[:)]`)

// regexpLetters: a pattern that spells letters of its own (not only classes and escapes), or is built from parts
func regexpLetters(e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.BasicLit:
		s, err := strconv.Unquote(v.Value)
		return err == nil && strings.ContainsFunc(reSyntax.ReplaceAllString(s, " "), unicode.IsLetter)
	case *ast.BinaryExpr:
		return regexpLetters(v.X) || regexpLetters(v.Y)
	}
	return true
}

func parentsOf(f *ast.File) map[ast.Node]ast.Node {
	out := map[ast.Node]ast.Node{}
	var stack []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if len(stack) > 0 {
			out[n] = stack[len(stack)-1]
		}
		stack = append(stack, n)
		return true
	})
	return out
}

// appliedTo: what a literal list or a compiled regexp is applied to, followed to its name when it is bound to one
func (x *index) appliedTo(sf *sourceFile, n ast.Expr, parents map[ast.Node]ast.Node, taint map[string]bool) []int {
	p := parents[n]
	for {
		if u, ok := p.(*ast.UnaryExpr); ok {
			n, p = u, parents[u]
			continue
		}
		break
	}
	switch v := p.(type) {
	case *ast.ValueSpec:
		for i, e := range v.Values {
			if e == n && i < len(v.Names) {
				return x.uses[sf.dir][v.Names[i].Name]
			}
		}
	case *ast.AssignStmt:
		for i, e := range v.Rhs {
			if e == n && i < len(v.Lhs) {
				return x.uses[sf.dir][lastName(v.Lhs[i])]
			}
		}
	case *ast.RangeStmt:
		return rangeUses(v, taint)
	case *ast.IndexExpr:
		if v.X == n {
			return []int{mayBeSaid(v.Index, taint)}
		}
	case *ast.CallExpr:
		if pkg, _ := callee(v); pkg == "slices" && len(v.Args) == 2 && v.Args[0] == n {
			return []int{mayBeSaid(v.Args[1], taint)}
		}
	case *ast.SelectorExpr: // regexp.MustCompile(…).MatchString(x)
		if c, ok := parents[v].(*ast.CallExpr); ok && len(c.Args) > 0 {
			return []int{mayBeSaid(c.Args[0], taint)}
		}
	case *ast.KeyValueExpr: // a tool schema's names, not words
		if k, ok := v.Key.(*ast.BasicLit); ok && (k.Value == `"required"` || k.Value == `"enum"`) {
			return []int{mechanic}
		}
	}
	return nil
}

// rangeUses: what the elements of a ranged list are held against
func rangeUses(r *ast.RangeStmt, taint map[string]bool) (out []int) {
	elem := map[string]bool{}
	for _, e := range []ast.Expr{r.Key, r.Value} {
		if id, ok := e.(*ast.Ident); ok && id.Name != "_" {
			elem[id.Name] = true
		}
	}
	isElem := func(e ast.Expr) bool {
		for {
			switch v := e.(type) {
			case *ast.Ident:
				return elem[v.Name]
			case *ast.SelectorExpr:
				e = v.X
			case *ast.BinaryExpr:
				id, ok := v.Y.(*ast.Ident)
				if ok && elem[id.Name] {
					return true
				}
				e = v.X
			default:
				return false
			}
		}
	}
	against := func(a, b ast.Expr) {
		if isElem(a) {
			out = append(out, mayBeSaid(b, taint))
		} else if isElem(b) {
			out = append(out, mayBeSaid(a, taint))
		}
	}
	ast.Inspect(r.Body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CallExpr:
			if s, ok := v.Fun.(*ast.SelectorExpr); ok && isElem(s.X) && len(v.Args) > 0 {
				out = append(out, mayBeSaid(v.Args[0], taint))
			} else if len(v.Args) == 2 {
				against(v.Args[0], v.Args[1])
			}
		case *ast.BinaryExpr:
			if v.Op == token.EQL || v.Op == token.NEQ {
				against(v.X, v.Y)
			}
		}
		return true
	})
	return out
}

var reMethods = regexp.MustCompile(`^(Match|Find|ReplaceAll|Split)`)

// collectUses: for each package, what each name is applied to where it is matched, looked up or ranged over
func (x *index) collectUses() {
	x.uses = map[string]map[string][]int{}
	for _, sf := range x.files {
		u := x.uses[sf.dir]
		if u == nil {
			u = map[string][]int{}
			x.uses[sf.dir] = u
		}
		for _, d := range sf.f.Decls {
			var taint map[string]bool
			if fd, ok := d.(*ast.FuncDecl); ok {
				taint = taintOf(fd)
			}
			ast.Inspect(d, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.CallExpr:
					pkg, name := callee(v)
					if s, ok := v.Fun.(*ast.SelectorExpr); ok && reMethods.MatchString(s.Sel.Name) && pkg != "regexp" && pkg != "strings" && pkg != "bytes" && len(v.Args) > 0 {
						u[lastName(s.X)] = append(u[lastName(s.X)], mayBeSaid(v.Args[0], taint))
					}
					if pkg == "slices" && (name == "Contains" || name == "Index") && len(v.Args) == 2 {
						u[lastName(v.Args[0])] = append(u[lastName(v.Args[0])], mayBeSaid(v.Args[1], taint))
					}
				case *ast.IndexExpr:
					if n := lastName(v.X); n != "" {
						u[n] = append(u[n], mayBeSaid(v.Index, taint))
					}
				case *ast.RangeStmt:
					if n := lastName(v.X); n != "" {
						u[n] = append(u[n], rangeUses(v, taint)...)
					}
				}
				return true
			})
		}
	}
}

func cleared(uses []int) bool {
	return len(uses) > 0 && !slices.ContainsFunc(uses, func(c int) bool { return c != mechanic })
}

// listShape: "words" when three or more of the entries read as language and nothing clears what they are held against
func (x *index) listShape(sf *sourceFile, c *ast.CompositeLit, entries []ast.Expr, parents map[ast.Node]ast.Node, taint map[string]bool) string {
	if naturals(entries) >= 3 && !isStruct(c) && !cleared(x.appliedTo(sf, c, parents, taint)) {
		return "words"
	}
	return "list"
}

// isStruct: a literal with fields: its strings are a record's, not a list of words
func isStruct(c *ast.CompositeLit) bool {
	if _, ok := c.Type.(*ast.MapType); ok || len(c.Elts) == 0 {
		return false
	}
	kv, ok := c.Elts[0].(*ast.KeyValueExpr)
	if !ok {
		return false
	}
	id, ok := kv.Key.(*ast.Ident)
	return ok && id.Obj == nil
}

// regexpShape: "words" when the pattern spells letters and nothing clears what it is matched against
func (x *index) regexpShape(sf *sourceFile, c *ast.CallExpr, name string, parents map[ast.Node]ast.Node, taint map[string]bool) string {
	if len(c.Args) == 0 || !regexpLetters(c.Args[0]) {
		return "list"
	}
	var uses []int
	if name == "MatchString" && len(c.Args) == 2 {
		uses = []int{mayBeSaid(c.Args[1], taint)}
	} else {
		uses = x.appliedTo(sf, c, parents, taint)
	}
	if cleared(uses) {
		return "list"
	}
	return "words"
}

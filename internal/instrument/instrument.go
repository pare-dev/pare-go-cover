package instrument

import (
	"bytes"
	_ "embed"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
)

//go:embed runtime.go.tmpl
var runtimeTemplate string

// ProbeKind distinguishes line probes from branch probes.
type ProbeKind uint8

const (
	ProbeLine ProbeKind = iota + 1
	ProbeBranch
)

// Probe describes a single instrumented line or branch point.
type Probe struct {
	ID   uint32
	File string
	Kind ProbeKind
	Line int
	From int
	To   int
}

// Registry tracks all probes across instrumented files.
type Registry struct {
	Probes []Probe
}

// NewRegistry creates an empty probe registry.
func NewRegistry() *Registry {
	return &Registry{}
}

// AddLine registers a line probe and returns its 1-based probe ID.
func (r *Registry) AddLine(file string, line int) uint32 {
	id := uint32(len(r.Probes) + 1)
	r.Probes = append(r.Probes, Probe{
		ID:   id,
		File: file,
		Kind: ProbeLine,
		Line: line,
	})
	return id
}

// AddBranch registers a branch probe [from, to] and returns its 1-based probe ID.
func (r *Registry) AddBranch(file string, from, to int) uint32 {
	id := uint32(len(r.Probes) + 1)
	r.Probes = append(r.Probes, Probe{
		ID:   id,
		File: file,
		Kind: ProbeBranch,
		From: from,
		To:   to,
	})
	return id
}

// MaxID returns the highest registered probe ID (0 if empty).
func (r *Registry) MaxID() uint32 {
	return uint32(len(r.Probes))
}

var formatNode = format.Node

// InstrumentFile parses a Go source file, instruments all executable lines and
// branch constructs (IfStmt, ForStmt, RangeStmt, SwitchStmt, TypeSwitchStmt,
// SelectStmt, and short-circuit && / ||), and returns formatted Go source.
// No OS-specific, build-tag, or environment masking is performed.
func InstrumentFile(reg *Registry, relPath string, src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}

	inst := &fileInstrumentor{
		fset:    fset,
		reg:     reg,
		relPath: relPath,
	}

	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			fn.Body.List = inst.instrumentStmtList(fn.Body.List)
		}
	}

	var buf bytes.Buffer
	if err := formatNode(&buf, fset, file); err != nil {
		return nil, fmt.Errorf("format %s: %w", relPath, err)
	}
	return buf.Bytes(), nil
}

// PackageName parses only the package clause of a Go source file.
func PackageName(filename string, src []byte) (string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.PackageClauseOnly)
	if err != nil {
		return "", err
	}
	return file.Name.Name, nil
}

// RuntimeSource generates the self-contained stdlib-only runtime helper file
// injected into each instrumented package via go test -overlay.
func RuntimeSource(pkgName string, maxProbeID uint32) []byte {
	size := maxProbeID + 1
	if size < 2 {
		size = 2
	}
	return []byte(fmt.Sprintf(runtimeTemplate, pkgName, size))
}

type fileInstrumentor struct {
	fset    *token.FileSet
	reg     *Registry
	relPath string
}

func (f *fileInstrumentor) lineOf(pos token.Pos) int {
	if !pos.IsValid() {
		return 1
	}
	line := f.fset.Position(pos).Line
	if line < 1 {
		return 1
	}
	return line
}

func (f *fileInstrumentor) firstLineOfBlock(b *ast.BlockStmt) int {
	if b == nil {
		return 1
	}
	if len(b.List) > 0 {
		return f.lineOf(b.List[0].Pos())
	}
	return f.lineOf(b.Lbrace)
}

func (f *fileInstrumentor) instrumentStmtList(stmts []ast.Stmt) []ast.Stmt {
	out := make([]ast.Stmt, 0, len(stmts)*2)
	for _, stmt := range stmts {
		switch s := stmt.(type) {
		case *ast.EmptyStmt:
			out = append(out, s)
		case *ast.DeclStmt:
			if gd, ok := s.Decl.(*ast.GenDecl); ok && (gd.Tok == token.CONST || gd.Tok == token.TYPE) {
				out = append(out, s)
				continue
			}
			lineID := f.reg.AddLine(f.relPath, f.lineOf(s.Pos()))
			out = append(out, hitStmt(lineID))
			f.instrumentDeclStmt(s)
			out = append(out, s)
		case *ast.LabeledStmt:
			// Do not insert a statement before a label; instrument the inner statement.
			s.Stmt = f.instrumentSingleStmt(s.Stmt)
			out = append(out, s)
		case *ast.RangeStmt:
			lineID := f.reg.AddLine(f.relPath, f.lineOf(s.Pos()))
			out = append(out, hitStmt(lineID))
			exitID := f.instrumentRangeStmt(s)
			out = append(out, s, hitStmt(exitID))
		default:
			lineID := f.reg.AddLine(f.relPath, f.lineOf(s.Pos()))
			out = append(out, hitStmt(lineID))
			out = append(out, f.instrumentSingleStmt(s))
		}
	}
	return out
}

func (f *fileInstrumentor) instrumentDeclStmt(s *ast.DeclStmt) {
	gd, ok := s.Decl.(*ast.GenDecl)
	if !ok || gd.Tok != token.VAR {
		return
	}
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, val := range vs.Values {
			vs.Values[i] = f.instrumentExpr(val)
		}
	}
}

func (f *fileInstrumentor) instrumentSingleStmt(stmt ast.Stmt) ast.Stmt {
	if stmt == nil {
		return nil
	}
	switch s := stmt.(type) {
	case *ast.IfStmt:
		f.instrumentIfStmt(s)
	case *ast.ForStmt:
		f.instrumentForStmt(s)
	case *ast.RangeStmt:
		_ = f.instrumentRangeStmt(s)
	case *ast.SwitchStmt:
		f.instrumentSwitchStmt(s)
	case *ast.TypeSwitchStmt:
		f.instrumentTypeSwitchStmt(s)
	case *ast.SelectStmt:
		f.instrumentSelectStmt(s)
	case *ast.BlockStmt:
		s.List = f.instrumentStmtList(s.List)
	default:
		f.instrumentLeafStmt(stmt)
	}
	return stmt
}

func (f *fileInstrumentor) instrumentLeafStmt(stmt ast.Stmt) {
	switch s := stmt.(type) {
	case *ast.AssignStmt:
		for i, rhs := range s.Rhs {
			s.Rhs[i] = f.instrumentExpr(rhs)
		}
	case *ast.ReturnStmt:
		for i, res := range s.Results {
			s.Results[i] = f.instrumentExpr(res)
		}
	case *ast.ExprStmt:
		s.X = f.instrumentExpr(s.X)
	case *ast.GoStmt:
		if s.Call != nil {
			f.instrumentCallArgs(s.Call)
		}
	case *ast.DeferStmt:
		if s.Call != nil {
			f.instrumentCallArgs(s.Call)
		}
	case *ast.SendStmt:
		s.Chan = f.instrumentExpr(s.Chan)
		s.Value = f.instrumentExpr(s.Value)
	case *ast.IncDecStmt:
		s.X = f.instrumentExpr(s.X)
	case *ast.LabeledStmt:
		s.Stmt = f.instrumentSingleStmt(s.Stmt)
	}
}

func (f *fileInstrumentor) instrumentIfStmt(s *ast.IfStmt) {
	if s.Init != nil {
		s.Init = f.instrumentSingleStmt(s.Init)
	}
	if s.Cond != nil {
		s.Cond = f.instrumentExpr(s.Cond)
	}
	fromLine := f.lineOf(s.If)

	// True branch
	trueLine := f.firstLineOfBlock(s.Body)
	trueID := f.reg.AddBranch(f.relPath, fromLine, trueLine)
	s.Body.List = append([]ast.Stmt{hitStmt(trueID)}, f.instrumentStmtList(s.Body.List)...)

	// False branch
	switch el := s.Else.(type) {
	case nil:
		falseID := f.reg.AddBranch(f.relPath, fromLine, -fromLine)
		s.Else = &ast.BlockStmt{
			List: []ast.Stmt{hitStmt(falseID)},
		}
	case *ast.BlockStmt:
		elseLine := f.firstLineOfBlock(el)
		falseID := f.reg.AddBranch(f.relPath, fromLine, elseLine)
		el.List = append([]ast.Stmt{hitStmt(falseID)}, f.instrumentStmtList(el.List)...)
	case *ast.IfStmt:
		elseLine := f.lineOf(el.If)
		falseID := f.reg.AddBranch(f.relPath, fromLine, elseLine)
		f.instrumentIfStmt(el)
		s.Else = &ast.BlockStmt{
			List: []ast.Stmt{hitStmt(falseID), el},
		}
	}
}

func (f *fileInstrumentor) instrumentForStmt(s *ast.ForStmt) {
	if s.Init != nil {
		s.Init = f.instrumentSingleStmt(s.Init)
	}
	if s.Post != nil {
		s.Post = f.instrumentSingleStmt(s.Post)
	}
	fromLine := f.lineOf(s.For)
	bodyLine := f.firstLineOfBlock(s.Body)
	s.Body.List = f.instrumentStmtList(s.Body.List)

	if s.Cond != nil {
		s.Cond = f.instrumentExpr(s.Cond)
		enterID := f.reg.AddBranch(f.relPath, fromLine, bodyLine)
		exitID := f.reg.AddBranch(f.relPath, fromLine, -fromLine)
		s.Cond = condExpr(s.Cond, enterID, exitID)
	} else {
		enterID := f.reg.AddBranch(f.relPath, fromLine, bodyLine)
		s.Body.List = append([]ast.Stmt{hitStmt(enterID)}, s.Body.List...)
	}
}

func (f *fileInstrumentor) instrumentRangeStmt(s *ast.RangeStmt) uint32 {
	if s.X != nil {
		s.X = f.instrumentExpr(s.X)
	}
	fromLine := f.lineOf(s.For)
	bodyLine := f.firstLineOfBlock(s.Body)
	enterID := f.reg.AddBranch(f.relPath, fromLine, bodyLine)
	exitID := f.reg.AddBranch(f.relPath, fromLine, -fromLine)
	s.Body.List = append([]ast.Stmt{hitStmt(enterID)}, f.instrumentStmtList(s.Body.List)...)
	return exitID
}

func (f *fileInstrumentor) instrumentSwitchStmt(s *ast.SwitchStmt) {
	if s.Init != nil {
		s.Init = f.instrumentSingleStmt(s.Init)
	}
	if s.Tag != nil {
		s.Tag = f.instrumentExpr(s.Tag)
	}
	fromLine := f.lineOf(s.Switch)
	hasDefault := false
	for _, stmt := range s.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		if cc.List == nil {
			hasDefault = true
		} else {
			for i, expr := range cc.List {
				cc.List[i] = f.instrumentExpr(expr)
			}
		}
		caseLine := f.lineOf(cc.Case)
		branchID := f.reg.AddBranch(f.relPath, fromLine, caseLine)
		cc.Body = append([]ast.Stmt{hitStmt(branchID)}, f.instrumentStmtList(cc.Body)...)
	}
	if !hasDefault {
		defID := f.reg.AddBranch(f.relPath, fromLine, -fromLine)
		s.Body.List = append(s.Body.List, &ast.CaseClause{
			Body: []ast.Stmt{hitStmt(defID)},
		})
	}
}

func (f *fileInstrumentor) instrumentTypeSwitchStmt(s *ast.TypeSwitchStmt) {
	if s.Init != nil {
		s.Init = f.instrumentSingleStmt(s.Init)
	}
	if s.Assign != nil {
		s.Assign = f.instrumentSingleStmt(s.Assign)
	}
	fromLine := f.lineOf(s.Switch)
	hasDefault := false
	for _, stmt := range s.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		if cc.List == nil {
			hasDefault = true
		}
		caseLine := f.lineOf(cc.Case)
		branchID := f.reg.AddBranch(f.relPath, fromLine, caseLine)
		cc.Body = append([]ast.Stmt{hitStmt(branchID)}, f.instrumentStmtList(cc.Body)...)
	}
	if !hasDefault {
		defID := f.reg.AddBranch(f.relPath, fromLine, -fromLine)
		s.Body.List = append(s.Body.List, &ast.CaseClause{
			Body: []ast.Stmt{hitStmt(defID)},
		})
	}
}

func (f *fileInstrumentor) instrumentSelectStmt(s *ast.SelectStmt) {
	fromLine := f.lineOf(s.Select)
	for _, stmt := range s.Body.List {
		cc, ok := stmt.(*ast.CommClause)
		if !ok {
			continue
		}
		commLine := f.lineOf(cc.Case)
		branchID := f.reg.AddBranch(f.relPath, fromLine, commLine)
		cc.Body = append([]ast.Stmt{hitStmt(branchID)}, f.instrumentStmtList(cc.Body)...)
	}
}

func (f *fileInstrumentor) instrumentExpr(expr ast.Expr) ast.Expr {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *ast.BinaryExpr:
		return f.instrumentBinaryExpr(e)
	case *ast.UnaryExpr:
		e.X = f.instrumentExpr(e.X)
		return e
	case *ast.ParenExpr:
		e.X = f.instrumentExpr(e.X)
		return e
	case *ast.CallExpr:
		f.instrumentCallArgs(e)
		return e
	case *ast.FuncLit:
		if e.Body != nil {
			e.Body.List = f.instrumentStmtList(e.Body.List)
		}
		return e
	case *ast.CompositeLit:
		for i, elt := range e.Elts {
			e.Elts[i] = f.instrumentExpr(elt)
		}
		return e
	default:
		return f.instrumentSubExpr(expr)
	}
}

func (f *fileInstrumentor) instrumentBinaryExpr(e *ast.BinaryExpr) ast.Expr {
	e.X = f.instrumentExpr(e.X)
	e.Y = f.instrumentExpr(e.Y)
	if e.Op == token.LAND {
		fromLine := f.lineOf(e.OpPos)
		rhsLine := f.lineOf(e.Y.Pos())
		rhsID := f.reg.AddBranch(f.relPath, fromLine, rhsLine)
		shortID := f.reg.AddBranch(f.relPath, fromLine, -fromLine)
		e.X = condExpr(e.X, rhsID, shortID)
	} else if e.Op == token.LOR {
		fromLine := f.lineOf(e.OpPos)
		rhsLine := f.lineOf(e.Y.Pos())
		shortID := f.reg.AddBranch(f.relPath, fromLine, -fromLine)
		rhsID := f.reg.AddBranch(f.relPath, fromLine, rhsLine)
		e.X = condExpr(e.X, shortID, rhsID)
	}
	return e
}

func (f *fileInstrumentor) instrumentSubExpr(expr ast.Expr) ast.Expr {
	switch e := expr.(type) {
	case *ast.KeyValueExpr:
		e.Key = f.instrumentExpr(e.Key)
		e.Value = f.instrumentExpr(e.Value)
		return e
	case *ast.IndexExpr:
		e.X = f.instrumentExpr(e.X)
		e.Index = f.instrumentExpr(e.Index)
		return e
	case *ast.SliceExpr:
		e.X = f.instrumentExpr(e.X)
		e.Low = f.instrumentExpr(e.Low)
		e.High = f.instrumentExpr(e.High)
		e.Max = f.instrumentExpr(e.Max)
		return e
	case *ast.SelectorExpr:
		e.X = f.instrumentExpr(e.X)
		return e
	case *ast.TypeAssertExpr:
		e.X = f.instrumentExpr(e.X)
		return e
	case *ast.StarExpr:
		e.X = f.instrumentExpr(e.X)
		return e
	default:
		return expr
	}
}

func (f *fileInstrumentor) instrumentCallArgs(call *ast.CallExpr) {
	call.Fun = f.instrumentExpr(call.Fun)
	for i, arg := range call.Args {
		call.Args[i] = f.instrumentExpr(arg)
	}
}

func hitStmt(id uint32) *ast.ExprStmt {
	return &ast.ExprStmt{
		X: &ast.CallExpr{
			Fun: ast.NewIdent("__pareHit"),
			Args: []ast.Expr{
				&ast.BasicLit{Kind: token.INT, Value: fmt.Sprintf("%d", id)},
			},
		},
	}
}

func condExpr(cond ast.Expr, trueID, falseID uint32) *ast.CallExpr {
	return &ast.CallExpr{
		Fun: ast.NewIdent("__pareCond"),
		Args: []ast.Expr{
			cond,
			&ast.BasicLit{Kind: token.INT, Value: fmt.Sprintf("%d", trueID)},
			&ast.BasicLit{Kind: token.INT, Value: fmt.Sprintf("%d", falseID)},
		},
	}
}

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type lockViolation struct {
	file   string
	line   int
	fnName string
	detail string
}

func exprIsAppMuMethod(call *ast.CallExpr, method string) (recv string, ok bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != method {
		return "", false
	}
	inner, ok := sel.X.(*ast.SelectorExpr)
	if !ok || inner.Sel.Name != "mu" {
		return "", false
	}
	id, ok := inner.X.(*ast.Ident)
	if !ok {
		return "", false
	}
	return id.Name, true
}

func isAppReceiver(fd *ast.FuncDecl) (string, bool) {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return "", false
	}
	field := fd.Recv.List[0]
	star, ok := field.Type.(*ast.StarExpr)
	if !ok {
		return "", false
	}
	ident, ok := star.X.(*ast.Ident)
	if !ok || ident.Name != "App" {
		return "", false
	}
	if len(field.Names) == 0 {
		return "", false
	}
	return field.Names[0].Name, true
}

func bodyAcquiresMu(body *ast.BlockStmt, recv string) bool {
	if body == nil {
		return false
	}
	found := false
	var walk func(n ast.Node)
	walk = func(n ast.Node) {
		if n == nil || found {
			return
		}
		switch x := n.(type) {
		case *ast.FuncLit:
			// Closures execute separately (e.g. button tap callbacks or goroutines).
			return
		case *ast.CallExpr:
			if r, ok := exprIsAppMuMethod(x, "Lock"); ok && r == recv {
				found = true
				return
			}
		}
		ast.Inspect(n, func(child ast.Node) bool {
			if child == nil || child == n {
				return true
			}
			if _, isLit := child.(*ast.FuncLit); isLit {
				return false
			}
			if call, ok := child.(*ast.CallExpr); ok {
				if r, ok := exprIsAppMuMethod(call, "Lock"); ok && r == recv {
					found = true
					return false
				}
			}
			return !found
		})
	}
	walk(body)
	return found
}

func scanFilesForMutexDeadlocks(fset *token.FileSet, files map[string]*ast.File) []lockViolation {
	// Pass 1: discover every *App method that directly calls <recv>.mu.Lock()
	lockingMethods := map[string]bool{}
	for _, f := range files {
		for _, decl := range f.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			recv, ok := isAppReceiver(fd)
			if !ok {
				continue
			}
			if bodyAcquiresMu(fd.Body, recv) {
				lockingMethods[fd.Name.Name] = true
			}
		}
	}

	var violations []lockViolation

	var scanStmts func(file, fnName, recv string, stmts []ast.Stmt, locked bool) bool
	scanBlock := func(file, fnName, recv string, block *ast.BlockStmt, locked bool) bool {
		if block == nil {
			return locked
		}
		return scanStmts(file, fnName, recv, block.List, locked)
	}

	var scanStmt func(file, fnName, recv string, s ast.Stmt, locked bool) (nextLocked bool, terminated bool)
	scanStmt = func(file, fnName, recv string, s ast.Stmt, locked bool) (bool, bool) {
		switch x := s.(type) {
		case *ast.ExprStmt:
			if call, ok := x.X.(*ast.CallExpr); ok {
				if r, ok := exprIsAppMuMethod(call, "Lock"); ok && r == recv {
					if locked {
						pos := fset.Position(call.Pos())
						violations = append(violations, lockViolation{
							file: file, line: pos.Line, fnName: fnName,
							detail: "nested " + recv + ".mu.Lock() while already locked",
						})
					}
					return true, false
				}
				if r, ok := exprIsAppMuMethod(call, "Unlock"); ok && r == recv {
					return false, false
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == recv {
						if locked && lockingMethods[sel.Sel.Name] {
							pos := fset.Position(call.Pos())
							violations = append(violations, lockViolation{
								file: file, line: pos.Line, fnName: fnName,
								detail: "calls " + recv + "." + sel.Sel.Name + "() (acquires mu.Lock) while " + recv + ".mu is held",
							})
						}
					}
				}
			}
			// Check inline expressions that might launch or define calls, without descending into FuncLit bodies here.
			return locked, false
		case *ast.DeferStmt:
			return locked, false
		case *ast.ReturnStmt:
			return locked, true
		case *ast.BlockStmt:
			return scanBlock(file, fnName, recv, x, locked), false
		case *ast.IfStmt:
			thenLocked := scanBlock(file, fnName, recv, x.Body, locked)
			thenEnds := blockTerminates(x.Body)
			if x.Else == nil {
				if thenEnds {
					return locked, false
				}
				return locked || thenLocked, false
			}
			elseLocked, elseEnds := scanStmt(file, fnName, recv, x.Else, locked)
			if thenEnds && elseEnds {
				return locked, true
			}
			if thenEnds {
				return elseLocked, false
			}
			if elseEnds {
				return thenLocked, false
			}
			return thenLocked || elseLocked, false
		case *ast.SwitchStmt:
			outLocked := locked
			sawAnyOpen := false
			hasDefault := false
			for _, st := range x.Body.List {
				cc, ok := st.(*ast.CaseClause)
				if !ok {
					continue
				}
				if cc.List == nil {
					hasDefault = true
				}
				branchLocked := scanStmts(file, fnName, recv, cc.Body, locked)
				if !stmtsTerminate(cc.Body) {
					sawAnyOpen = true
					outLocked = outLocked || branchLocked
				}
			}
			if hasDefault && !sawAnyOpen {
				return locked, true
			}
			if !sawAnyOpen {
				return locked, false
			}
			return outLocked, false
		case *ast.SelectStmt:
			outLocked := locked
			for _, st := range x.Body.List {
				cc, ok := st.(*ast.CommClause)
				if !ok {
					continue
				}
				if !stmtsTerminate(cc.Body) {
					outLocked = scanStmts(file, fnName, recv, cc.Body, locked)
				}
			}
			return outLocked, false
		case *ast.ForStmt:
			_ = scanBlock(file, fnName, recv, x.Body, locked)
			return locked, false
		case *ast.RangeStmt:
			_ = scanBlock(file, fnName, recv, x.Body, locked)
			return locked, false
		}
		return locked, false
	}

	scanStmts = func(file, fnName, recv string, stmts []ast.Stmt, locked bool) bool {
		cur := locked
		for _, s := range stmts {
			next, term := scanStmt(file, fnName, recv, s, cur)
			cur = next
			if term {
				break
			}
		}
		return cur
	}

	// Pass 2: check every *App method and every closure capturing an *App receiver name.
	for name, f := range files {
		for _, decl := range f.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			recv, isApp := isAppReceiver(fd)
			if !isApp {
				continue
			}
			fnName := fd.Name.Name
			_ = scanBlock(name, fnName, recv, fd.Body, false)
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				lit, ok := n.(*ast.FuncLit)
				if !ok || lit.Body == nil {
					return true
				}
				_ = scanBlock(name, fnName+"$closure", recv, lit.Body, false)
				return true
			})
		}
	}
	return violations
}

func blockTerminates(b *ast.BlockStmt) bool {
	if b == nil {
		return false
	}
	return stmtsTerminate(b.List)
}

func stmtsTerminate(stmts []ast.Stmt) bool {
	if len(stmts) == 0 {
		return false
	}
	_, ok := stmts[len(stmts)-1].(*ast.ReturnStmt)
	return ok
}

func TestNoDoubleMutexLockAST(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Clean(name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		files[name] = f
	}
	if len(files) == 0 {
		t.Fatalf("no Go source files found")
	}
	if vs := scanFilesForMutexDeadlocks(fset, files); len(vs) > 0 {
		for _, v := range vs {
			t.Errorf("%s:%d in %s: %s", v.file, v.line, v.fnName, v.detail)
		}
	}
}

func TestLockCheckDetectsSyntheticBugs(t *testing.T) {
	src := `package main
type App struct { mu struct{ Lock, Unlock func() } }
func (a *App) helper() {
	a.mu.Lock()
	a.mu.Unlock()
}
func (a *App) helperLocked() {}
func (a *App) badDouble() {
	a.mu.Lock()
	a.mu.Lock()
	a.mu.Unlock()
}
func (a *App) badCall() {
	a.mu.Lock()
	a.helper()
	a.mu.Unlock()
}
func (a *App) good() {
	a.mu.Lock()
	a.helperLocked()
	a.mu.Unlock()
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "synthetic.go", src, 0)
	if err != nil {
		t.Fatalf("parse synthetic: %v", err)
	}
	vs := scanFilesForMutexDeadlocks(fset, map[string]*ast.File{"synthetic.go": f})
	if len(vs) != 2 {
		t.Fatalf("expected 2 violations (badDouble + badCall), got %d: %+v", len(vs), vs)
	}
}

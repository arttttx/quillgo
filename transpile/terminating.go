package transpile

import (
	"go/ast"
	"go/token"
	"go/types"
)

// Терминирующие операторы по спецификации Go («Terminating statements»).
// После них неявный `return nil` в конце ?-функции недостижим: компилятор
// его стерпит, но go vet сообщит «unreachable code».

// isTerminatingList: список операторов кончается терминирующим.
func isTerminatingList(info *types.Info, list []ast.Stmt, label string) bool {
	for len(list) > 0 {
		if _, ok := list[len(list)-1].(*ast.EmptyStmt); !ok {
			break
		}
		list = list[:len(list)-1]
	}
	return len(list) > 0 && isTerminating(info, list[len(list)-1], label)
}

func isTerminating(info *types.Info, s ast.Stmt, label string) bool {
	switch s := s.(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.BranchStmt:
		return s.Tok == token.GOTO || s.Tok == token.FALLTHROUGH
	case *ast.ExprStmt:
		call, ok := ast.Unparen(s.X).(*ast.CallExpr)
		if !ok {
			return false
		}
		id, ok := ast.Unparen(call.Fun).(*ast.Ident)
		if !ok {
			return false
		}
		b, ok := info.Uses[id].(*types.Builtin)
		return ok && b.Name() == "panic"
	case *ast.LabeledStmt:
		return isTerminating(info, s.Stmt, s.Label.Name)
	case *ast.BlockStmt:
		return isTerminatingList(info, s.List, "")
	case *ast.IfStmt:
		return s.Else != nil && isTerminating(info, s.Body, "") && isTerminating(info, s.Else, label)
	case *ast.SwitchStmt:
		return isTerminatingClauses(info, s.Body, label)
	case *ast.TypeSwitchStmt:
		return isTerminatingClauses(info, s.Body, label)
	case *ast.SelectStmt:
		for _, c := range s.Body.List {
			cc := c.(*ast.CommClause)
			if !isTerminatingList(info, cc.Body, "") || hasBreakList(cc.Body, label, true) {
				return false
			}
		}
		return true
	case *ast.ForStmt:
		return s.Cond == nil && !hasBreak(s.Body, label, true)
	}
	return false
}

// isTerminatingClauses: switch с default, каждая ветка которого терминирует
// (или кончается fallthrough) и не содержит break этого switch.
func isTerminatingClauses(info *types.Info, body *ast.BlockStmt, label string) bool {
	hasDefault := false
	for _, c := range body.List {
		cc := c.(*ast.CaseClause)
		if cc.List == nil {
			hasDefault = true
		}
		if !isTerminatingList(info, cc.Body, "") || hasBreakList(cc.Body, label, true) {
			return false
		}
	}
	return hasDefault
}

func hasBreakList(list []ast.Stmt, label string, implicit bool) bool {
	for _, s := range list {
		if hasBreak(s, label, implicit) {
			return true
		}
	}
	return false
}

// hasBreak: s содержит break, относящийся к оператору с меткой label
// (implicit — и break без метки, если он не во вложенном for/switch/select).
func hasBreak(s ast.Stmt, label string, implicit bool) bool {
	switch s := s.(type) {
	case *ast.BranchStmt:
		if s.Tok == token.BREAK {
			if s.Label == nil {
				return implicit
			}
			return s.Label.Name == label
		}
	case *ast.LabeledStmt:
		return hasBreak(s.Stmt, label, implicit)
	case *ast.BlockStmt:
		return hasBreakList(s.List, label, implicit)
	case *ast.IfStmt:
		return hasBreak(s.Body, label, implicit) || (s.Else != nil && hasBreak(s.Else, label, implicit))
	case *ast.CaseClause:
		return hasBreakList(s.Body, label, implicit)
	case *ast.CommClause:
		return hasBreakList(s.Body, label, implicit)
	case *ast.SwitchStmt:
		return label != "" && hasBreak(s.Body, label, false)
	case *ast.TypeSwitchStmt:
		return label != "" && hasBreak(s.Body, label, false)
	case *ast.SelectStmt:
		return label != "" && hasBreak(s.Body, label, false)
	case *ast.ForStmt:
		return label != "" && hasBreak(s.Body, label, false)
	case *ast.RangeStmt:
		return label != "" && hasBreak(s.Body, label, false)
	}
	return false
}

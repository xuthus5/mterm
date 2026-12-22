package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestThemeColorsUseSemanticTokens(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.CallExpr:
				if sel, ok := n.Fun.(*ast.SelectorExpr); ok {
					if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == "s" &&
						(sel.Sel.Name == "Hex" || sel.Sel.Name == "RGBA") {
						t.Errorf("%s:%d uses raw theme color %s; use s.Palette or AppTokens", path, fset.Position(n.Pos()).Line, sel.Sel.Name)
					}
				}
			case *ast.KeyValueExpr:
				if ident, ok := n.Key.(*ast.Ident); ok && ident.Name == "BackgroundColor" {
					if _, ok := n.Value.(*ast.BasicLit); ok {
						t.Errorf("%s:%d hardcodes window BackgroundColor; derive it from the resolved theme", path, fset.Position(n.Pos()).Line)
					}
				}
			}
			return true
		})
	}
}

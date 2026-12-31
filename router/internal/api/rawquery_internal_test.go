package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

/* A guard against the leak coming back.
 *
 * redact.go fixed the two call sites that existed. Nothing stops a third from
 * being added -- `"query", r.URL.RawQuery` is the obvious thing to type, it
 * looks right, and it would pass every other test in this package, because
 * the tests that would catch it are the ones nobody has written yet for the
 * new line.
 *
 * So this reads the package's own source and insists that every use of
 * RawQuery sits inside a redactQuery() call.
 *
 * WHY THE AST AND NOT A grep
 * The first version matched source text and failed immediately -- on the
 * comment in redact.go that quotes `r.URL.RawQuery` while explaining the bug.
 * A guard that cannot tell code from prose about code would have to be either
 * silenced or weakened, and both of those end with it being deleted. Parsing
 * costs about ten more lines and has no such failure mode.
 */

func TestRawQueryIsNeverUsedOutsideRedactQuery(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("globbing the package: %v", err)
	}

	fset := token.NewFileSet()
	found := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		// Comments are not requested, so prose about RawQuery cannot trip this.
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}

		// Every argument span of a redactQuery(...) call. A RawQuery landing
		// inside one of these is wrapped; anywhere else it is bare.
		var wrapped [][2]token.Pos
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "redactQuery" {
				for _, arg := range call.Args {
					wrapped = append(wrapped, [2]token.Pos{arg.Pos(), arg.End()})
				}
			}
			return true
		})

		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "RawQuery" {
				return true
			}
			found++
			for _, span := range wrapped {
				if sel.Pos() >= span[0] && sel.End() <= span[1] {
					return true
				}
			}
			t.Errorf("%s: RawQuery used outside redactQuery()\n"+
				"A door-to-door query carries the caller's position to about a metre. "+
				"Wrap it in redactQuery() (see redact.go) rather than using it raw.",
				fset.Position(sel.Pos()))
			return true
		})
	}

	// Without this the test passes when the field is renamed or the call
	// sites vanish, and proves nothing at all.
	if found == 0 {
		t.Error("found no uses of RawQuery; this guard is no longer wired to anything")
	}
}

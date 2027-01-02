package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

/* A guard against the NaN hole coming back.
 *
 * parseFinite fixed the three call sites that existed. Nothing stops a fourth
 * from being added, and `strconv.ParseFloat(v, 64)` is the obvious thing to
 * type. It looks right, it compiles, and the bounds check written next to it
 * will look airtight while silently admitting NaN -- because every comparison
 * with NaN is false, so `v < lo || v > hi` is false for it.
 *
 * That is what made the original bug hard to see by reading: the validation
 * was present, it was just not validation.
 *
 * So this reads the package's own source and insists that the only
 * strconv.ParseFloat in it is the one inside parseFinite.
 *
 * WHY THE AST AND NOT A grep: the same reason as the RawQuery guard next
 * door -- parseFinite's own doc comment names strconv.ParseFloat twice while
 * explaining the bug, and a text match would trip on the prose. Comments are
 * not requested from the parser, so they cannot.
 */

func TestParseFloatIsOnlyCalledInsideParseFinite(t *testing.T) {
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
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}

		// The body span of func parseFinite. A ParseFloat inside it is the
		// sanctioned one; anywhere else it is a new unguarded boundary.
		var allowed [2]token.Pos
		ast.Inspect(file, func(n ast.Node) bool {
			fn, ok := n.(*ast.FuncDecl)
			if ok && fn.Name.Name == "parseFinite" && fn.Body != nil {
				allowed = [2]token.Pos{fn.Body.Pos(), fn.Body.End()}
			}
			return true
		})

		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "ParseFloat" {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "strconv" {
				return true
			}
			found++
			if allowed[1] != 0 && sel.Pos() >= allowed[0] && sel.End() <= allowed[1] {
				return true
			}
			t.Errorf("%s: strconv.ParseFloat called outside parseFinite()\n"+
				"ParseFloat accepts \"NaN\", and a `v < lo || v > hi` bounds check "+
				"does not reject it. Use parseFinite() (see route.go).",
				fset.Position(sel.Pos()))
			return true
		})
	}

	// Without this the test passes when parseFinite is renamed or its call
	// sites vanish, and proves nothing at all -- the exact failure mode that
	// tools/check_docs.py and the benchmark fingerprint were each written
	// twice to avoid.
	if found == 0 {
		t.Error("found no calls to strconv.ParseFloat; this guard is no longer wired to anything")
	}
}

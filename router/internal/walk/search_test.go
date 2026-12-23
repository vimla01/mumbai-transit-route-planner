package walk_test

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lokal/internal/feedtest"
	"lokal/internal/walk"
)

// lattice builds an n x n street grid and returns the graph plus node ids.
func lattice(t *testing.T, rows, cols int) (*walk.Graph, [][]int32) {
	t.Helper()
	b := feedtest.New().Stops("A", "B")
	b.Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"))
	ids := b.WalkLattice(19.000, 72.800, 19.000+0.009*float64(rows-1), 72.800+0.009*float64(cols-1), rows, cols)
	_, g := b.LoadWithWalk(t)
	return g, ids
}

func TestSecondsMatchesTheWalkingSpeed(t *testing.T) {
	// 4.5 km/h is 1.25 m/s, so a kilometre is 800 seconds.
	if got := walk.Seconds(1000); got != 800 {
		t.Fatalf("1000 m = %d s, want 800", got)
	}
	if got := walk.Seconds(0); got != 0 {
		t.Fatalf("0 m = %d s, want 0", got)
	}
	// Rounded up, so a transfer is never promised shorter than it is.
	if got := walk.Seconds(1); got != 1 {
		t.Fatalf("1 m = %d s, want 1", got)
	}
}

func TestLoadRejectsSparseNodeIDs(t *testing.T) {
	// The exporter writes dense ids 0..n-1; anything else means the two files
	// disagree and indexing straight into arrays would be wrong.
	dir := t.TempDir()
	writeFile(t, dir, "walk_nodes.txt", "node_id,lat,lon\n0,19.0,72.8\n5,19.1,72.8\n")
	writeFile(t, dir, "walk_edges.txt", "from_node,to_node,metres\n0,1,100\n")
	if _, err := walk.Load(dir); err == nil {
		t.Fatal("expected sparse node ids to be rejected")
	}
}

func TestLoadRejectsOutOfRangeEdge(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "walk_nodes.txt", "node_id,lat,lon\n0,19.0,72.8\n1,19.001,72.8\n")
	writeFile(t, dir, "walk_edges.txt", "from_node,to_node,metres\n0,9,100\n")
	if _, err := walk.Load(dir); err == nil {
		t.Fatal("expected an edge pointing outside the node set to be rejected")
	}
}

func TestLoadRejectsNegativeLength(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "walk_nodes.txt", "node_id,lat,lon\n0,19.0,72.8\n1,19.001,72.8\n")
	writeFile(t, dir, "walk_edges.txt", "from_node,to_node,metres\n0,1,-5\n")
	if _, err := walk.Load(dir); err == nil {
		t.Fatal("a negative edge length would break Dijkstra; it must be rejected")
	}
}

func TestLoadRejectsEdgeShorterThanItsStraightLine(t *testing.T) {
	// Such an edge is geometrically impossible and makes the A* heuristic
	// inadmissible, so A* would return slightly-too-long paths while claiming
	// optimality. Caught at load rather than silently routed on.
	dir := t.TempDir()
	writeFile(t, dir, "walk_nodes.txt", "node_id,lat,lon\n0,19.000,72.800\n1,19.100,72.800\n")
	writeFile(t, dir, "walk_edges.txt", "from_node,to_node,metres\n0,1,100\n1,0,100\n")
	if _, err := walk.Load(dir); err == nil {
		t.Fatal("expected an impossibly short edge to be rejected")
	}
}

func TestMissingFilesGiveAHelpfulError(t *testing.T) {
	if _, err := walk.Load(t.TempDir()); err == nil {
		t.Fatal("expected an error when the walk graph is absent")
	}
}

func TestAStarOnALattice(t *testing.T) {
	g, ids := lattice(t, 5, 5)
	s := walk.NewSearcher(g)

	// Same node.
	if d, _, ok := s.AStar(ids[0][0], ids[0][0]); !ok || d != 0 {
		t.Fatalf("self distance = %v ok=%v", d, ok)
	}

	// Adjacent nodes: one lattice step, about 1 km.
	d, _, ok := s.AStar(ids[0][0], ids[0][1])
	if !ok {
		t.Fatal("adjacent nodes unreachable")
	}
	if math.Abs(d-947) > 60 {
		t.Fatalf("one step = %.0f m, want about 947", d)
	}

	// Opposite corners: a lattice has no diagonals, so the shortest path is
	// the Manhattan distance of 4 + 4 = 8 steps.
	diag, _, ok := s.AStar(ids[0][0], ids[4][4])
	if !ok {
		t.Fatal("corner to corner unreachable")
	}
	straight := g.StraightLineM(ids[0][0], ids[4][4])
	if diag <= straight {
		t.Fatalf("lattice path %.0f m should exceed the straight line %.0f m", diag, straight)
	}
}

// TestAStarAgreesWithDijkstra is the important one. A* is only correct while
// its heuristic never over-estimates; if it did, it would return fast wrong
// answers. Plain Dijkstra uses no heuristic, so agreement across many pairs is
// evidence the heuristic is admissible on this graph.
func TestAStarAgreesWithDijkstra(t *testing.T) {
	g, _ := lattice(t, 8, 8)
	s := walk.NewSearcher(g)
	n := int32(g.NumNodes())

	var astarSettled, dijkstraSettled int
	pairs := 0
	for a := int32(0); a < n; a++ {
		for b := int32(0); b < n; b++ {
			da, sa, oka := s.AStar(a, b)
			db, sb, okb := s.Dijkstra(a, b)
			if oka != okb {
				t.Fatalf("%d->%d: A* found=%v but Dijkstra found=%v", a, b, oka, okb)
			}
			if !oka {
				continue
			}
			if math.Abs(da-db) > 1e-6 {
				t.Fatalf("%d->%d: A* %.6f m, Dijkstra %.6f m", a, b, da, db)
			}
			astarSettled += sa.NodesSettled
			dijkstraSettled += sb.NodesSettled
			pairs++
		}
	}
	t.Logf("%d pairs agreed; A* settled %d nodes, Dijkstra %d (%.2fx)",
		pairs, astarSettled, dijkstraSettled,
		float64(dijkstraSettled)/math.Max(float64(astarSettled), 1))
	// The heuristic must actually be doing something, or there is no point
	// paying for it.
	if astarSettled > dijkstraSettled {
		t.Errorf("A* settled MORE nodes (%d) than Dijkstra (%d); the heuristic is not helping",
			astarSettled, dijkstraSettled)
	}
}

func TestAStarAgreesWithDijkstraOnRandomWeights(t *testing.T) {
	// Explicit edge lengths longer than the geometry, as a footbridge or a
	// detour round a rail corridor would be. The heuristic stays admissible
	// because real lengths only ever exceed the straight line.
	rng := rand.New(rand.NewSource(99))
	b := feedtest.New().Stops("A", "B")
	b.Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"))
	ids := b.WalkLattice(19.0, 72.8, 19.036, 72.836, 5, 5)
	// Add a few long-way-round links. Each is given a length well above the
	// straight line between its endpoints, as any real street is -- an edge
	// shorter than its own chord is geometrically impossible and the loader
	// rejects it (see Graph.checkEdgeLengths).
	_, probe := b.LoadWithWalk(t)
	for i := 0; i < 10; i++ {
		r1, c1 := rng.Intn(5), rng.Intn(5)
		r2, c2 := rng.Intn(5), rng.Intn(5)
		if ids[r1][c1] == ids[r2][c2] {
			continue
		}
		straight := probe.StraightLineM(ids[r1][c1], ids[r2][c2])
		b.WalkEdgeLength(ids[r1][c1], ids[r2][c2], straight*(1.2+rng.Float64()*2.0))
	}
	_, g := b.LoadWithWalk(t)
	s := walk.NewSearcher(g)
	for a := int32(0); a < int32(g.NumNodes()); a++ {
		for z := int32(0); z < int32(g.NumNodes()); z++ {
			da, _, oka := s.AStar(a, z)
			db, _, okb := s.Dijkstra(a, z)
			if oka != okb || math.Abs(da-db) > 1e-6 {
				t.Fatalf("%d->%d: A* %.6f (%v), Dijkstra %.6f (%v)", a, z, da, oka, db, okb)
			}
		}
	}
}

func TestUnreachableNode(t *testing.T) {
	b := feedtest.New().Stops("A", "B")
	b.Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"))
	n0 := b.WalkNode(19.0, 72.8)
	n1 := b.WalkNode(19.001, 72.8)
	b.WalkEdge(n0, n1)
	island := b.WalkNode(19.5, 72.8) // no edges at all
	_, g := b.LoadWithWalk(t)

	s := walk.NewSearcher(g)
	if _, _, ok := s.AStar(n0, island); ok {
		t.Fatal("an isolated node should be unreachable")
	}
	if _, _, ok := s.Dijkstra(n0, island); ok {
		t.Fatal("an isolated node should be unreachable by Dijkstra too")
	}
}

func TestOutOfRangeNodesAreNotFound(t *testing.T) {
	g, _ := lattice(t, 3, 3)
	s := walk.NewSearcher(g)
	if _, _, ok := s.AStar(0, 9999); ok {
		t.Fatal("an out-of-range target should not be found")
	}
	if _, _, ok := s.AStar(-1, 0); ok {
		t.Fatal("a negative source should not be found")
	}
}

func TestToTargetsMatchesAStarForEveryTarget(t *testing.T) {
	g, ids := lattice(t, 6, 6)
	s := walk.NewSearcher(g)
	from := ids[0][0]
	var targets []int32
	for r := 0; r < 6; r++ {
		targets = append(targets, ids[r][5])
	}
	got, _ := s.ToTargets(from, targets, 100000)
	for _, tgt := range targets {
		want, _, ok := s.AStar(from, tgt)
		if !ok {
			t.Fatalf("A* could not reach %d", tgt)
		}
		if math.Abs(got[tgt]-want) > 1e-6 {
			t.Fatalf("target %d: ToTargets %.6f, A* %.6f", tgt, got[tgt], want)
		}
	}
}

func TestToTargetsRespectsTheCutoff(t *testing.T) {
	g, ids := lattice(t, 6, 6)
	s := walk.NewSearcher(g)
	got, _ := s.ToTargets(ids[0][0], []int32{ids[0][1], ids[5][5]}, 1500)
	if _, ok := got[ids[0][1]]; !ok {
		t.Fatal("the adjacent node is within 1500 m and should be reported")
	}
	if _, ok := got[ids[5][5]]; ok {
		t.Fatal("the far corner is beyond 1500 m and should not be reported")
	}
}

func TestSearcherIsReusable(t *testing.T) {
	// Scratch is reused via generation stamps rather than clearing; a stale
	// stamp would make a second query return the first one's distances.
	g, ids := lattice(t, 5, 5)
	s := walk.NewSearcher(g)
	first, _, _ := s.AStar(ids[0][0], ids[0][4])
	other, _, _ := s.AStar(ids[0][0], ids[4][0])
	again, _, _ := s.AStar(ids[0][0], ids[0][4])
	if math.Abs(first-again) > 1e-9 {
		t.Fatalf("repeated query gave %.6f then %.6f", first, again)
	}
	if first == 0 || other == 0 {
		t.Fatal("distances should be non-zero")
	}
}

// ---- real walk graph ----

func TestRealWalkGraphLoads(t *testing.T) {
	g := feedtest.LoadRealWalkGraph(t)
	if g.NumNodes() < 1000 {
		t.Fatalf("only %d nodes; the export looks truncated", g.NumNodes())
	}
	if g.NumEdges() < g.NumNodes() {
		t.Fatalf("%d edges for %d nodes; too sparse to be a street network",
			g.NumEdges(), g.NumNodes())
	}
	t.Logf("walk graph: %d nodes, %d directed edges", g.NumNodes(), g.NumEdges())

	// Every edge must be traversable both ways for a pedestrian.
	for n := int32(0); n < int32(g.NumNodes()) && n < 5000; n++ {
		for e := g.EdgeStart[n]; e < g.EdgeStart[n+1]; e++ {
			target := g.EdgeTarget[e]
			found := false
			for be := g.EdgeStart[target]; be < g.EdgeStart[target+1]; be++ {
				if g.EdgeTarget[be] == n {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("edge %d->%d has no reverse", n, target)
			}
		}
	}
}

func TestRealGraphAStarAgreesWithDijkstra(t *testing.T) {
	g := feedtest.LoadRealWalkGraph(t)
	s := walk.NewSearcher(g)
	rng := rand.New(rand.NewSource(4242))
	n := int32(g.NumNodes())

	var astar, dij int
	checked := 0
	for i := 0; i < 150; i++ {
		a, b := rng.Int31n(n), rng.Int31n(n)
		da, sa, oka := s.AStar(a, b)
		db, sb, okb := s.Dijkstra(a, b)
		if oka != okb {
			t.Fatalf("%d->%d: A* found=%v, Dijkstra found=%v", a, b, oka, okb)
		}
		if !oka {
			continue
		}
		if math.Abs(da-db) > 1e-6 {
			t.Fatalf("%d->%d: A* %.4f m, Dijkstra %.4f m", a, b, da, db)
		}
		// Sanity: no path can be shorter than the straight line.
		if straight := g.StraightLineM(a, b); da < straight-1e-6 {
			t.Fatalf("%d->%d: path %.4f m is shorter than the straight line %.4f m", a, b, da, straight)
		}
		astar += sa.NodesSettled
		dij += sb.NodesSettled
		checked++
	}
	if checked == 0 {
		t.Fatal("no reachable pairs sampled")
	}
	t.Logf("%d random pairs agreed; A* settled %d nodes, Dijkstra %d (%.2fx fewer)",
		checked, astar, dij, float64(dij)/math.Max(float64(astar), 1))
	if astar > dij {
		t.Errorf("A* settled more nodes than Dijkstra; the heuristic is not helping")
	}
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tryRealGraph loads the exported network if it exists, for the benchmarks.
func tryRealGraph() (*walk.Graph, bool) {
	dir, err := filepath.Abs(filepath.Join("..", "..", "..", "data", "gtfs"))
	if err != nil {
		return nil, false
	}
	if _, err := os.Stat(filepath.Join(dir, "walk_nodes.txt")); err != nil {
		return nil, false
	}
	g, err := walk.Load(dir)
	if err != nil {
		return nil, false
	}
	return g, true
}

// latticeGraph builds a lattice without needing a *testing.T, so benchmarks
// can use it too.
func latticeGraph(tb testing.TB, rows, cols int) *walk.Graph {
	tb.Helper()
	dir := tb.TempDir()
	var nodes, edges strings.Builder
	nodes.WriteString("node_id,lat,lon\n")
	id := func(r, c int) int { return r*cols + c }
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			nodes.WriteString(fmt.Sprintf("%d,%.7f,%.7f\n",
				id(r, c), 19.0+float64(r)*0.0009, 72.8+float64(c)*0.0009))
		}
	}
	edges.WriteString("from_node,to_node,metres\n")
	add := func(a, b int, m float64) {
		edges.WriteString(fmt.Sprintf("%d,%d,%.2f\n", a, b, m))
		edges.WriteString(fmt.Sprintf("%d,%d,%.2f\n", b, a, m))
	}
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			if c+1 < cols {
				add(id(r, c), id(r, c+1), 95.0)
			}
			if r+1 < rows {
				add(id(r, c), id(r+1, c), 100.0)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "walk_nodes.txt"), []byte(nodes.String()), 0o644); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "walk_edges.txt"), []byte(edges.String()), 0o644); err != nil {
		tb.Fatal(err)
	}
	g, err := walk.Load(dir)
	if err != nil {
		tb.Fatal(err)
	}
	return g
}

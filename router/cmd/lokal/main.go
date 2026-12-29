// Command lokal is a query tool for the Lokal routing engine.
//
// Phase 5 will put a REST API in front of the same engine; for now this is how
// a journey is inspected by hand.
//
//	lokal -from ANDHERI -to CSMT -depart 09:00 -day weekday
//	lokal -from-at 19.0280,72.8370 -to-at 18.9340,72.8270 -depart 09:00
//	lokal -serve -addr :8080
//	lokal -stops
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"lokal/internal/api"
	"lokal/internal/gtfs"
	"lokal/internal/plan"
	"lokal/internal/raptor"
	"lokal/internal/tddijkstra"
	"lokal/internal/walk"
)

func main() {
	var (
		feedDir    = flag.String("feed", "../data/gtfs", "directory holding the GTFS feed")
		from       = flag.String("from", "", "origin stop_id")
		to         = flag.String("to", "", "destination stop_id")
		depart     = flag.String("depart", "09:00", "departure time HH:MM")
		day        = flag.String("day", "weekday", "day of week, or weekday/weekend")
		rounds     = flag.Int("rounds", raptor.DefaultMaxRounds, "maximum trips per journey")
		list       = flag.Bool("stops", false, "list stop ids and exit")
		fromAt     = flag.String("from-at", "", "origin as lat,lng (door-to-door routing)")
		toAt       = flag.String("to-at", "", "destination as lat,lng (door-to-door routing)")
		kAccess    = flag.Int("k", plan.DefaultMaxAccessStations, "candidate stations per end")
		maxWalk    = flag.Float64("max-walk", plan.DefaultMaxAccessMetres, "longest street walk, metres")
		oracle     = flag.Bool("oracle", false, "also run time-dependent Dijkstra and compare")
		serve      = flag.Bool("serve", false, "run the HTTP API instead of a one-off query")
		addr       = flag.String("addr", ":8080", "address to listen on with -serve")
		cors       = flag.String("cors", "", "allow this browser origin (empty disables CORS)")
		timeout    = flag.Duration("timeout", api.DefaultTimeout, "per-request timeout with -serve")
		footpaths  = flag.String("footpaths", "closure", "footpath relaxation: closure or dijkstra")
		verbose    = flag.Bool("v", false, "verbose logging")
		pprofAddr  = flag.String("pprof", "", "serve pprof on this address, e.g. 127.0.0.1:6060 (empty disables it)")
		pprofBlock = flag.Bool("pprof-contention", false, "also profile blocking and mutex contention (adds overhead; skews throughput)")
	)
	flag.Parse()

	fpStrategy, err := parseFootpathStrategy(*footpaths)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}

	level := slog.LevelWarn
	if *verbose {
		level = slog.LevelInfo
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	// Opt-in only. See pprof.go for why this is a separate listener rather
	// than a route on the API router.
	if *pprofAddr != "" {
		startPprof(*pprofAddr, *pprofBlock, log)
	}

	feed, stats, err := gtfs.Load(*feedDir, log)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: loading feed from %s: %v\n", *feedDir, err)
		os.Exit(1)
	}

	// An expired timetable is not a reason to refuse to start -- Mumbai's
	// suburban schedule changes slowly, and going dark on the expiry date
	// helps nobody. It IS a reason to say so on stderr, before any answer
	// goes out, and whether or not anyone is reading the structured log.
	// stderr rather than the logger because -v defaults off, and this is
	// precisely the thing that must not depend on a verbosity flag.
	if status := feed.Validity.StatusAt(time.Now()); !status.OK() {
		fmt.Fprintf(os.Stderr, "warning: %s\n", feed.Validity.Describe(time.Now()))
	} else if status == gtfs.FeedExpiringSoon {
		fmt.Fprintf(os.Stderr, "notice: %s\n", feed.Validity.Describe(time.Now()))
	}

	if *serve {
		runServer(feed, *feedDir, *addr, *cors, *timeout, fpStrategy, log)
		return
	}

	if *list {
		ids := make([]string, len(feed.StopIDs))
		copy(ids, feed.StopIDs)
		sort.Strings(ids)
		for _, id := range ids {
			p, _ := feed.StopByID(id)
			fmt.Printf("%-24s %-24s %9.5f %9.5f\n", id, feed.StopNames[p], feed.StopLat[p], feed.StopLon[p])
		}
		return
	}

	departAt, err := parseClock(*depart)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	d, err := gtfs.ParseDay(*day)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}

	// Door-to-door mode: needs the walking network as well as the timetable.
	if *fromAt != "" || *toAt != "" {
		if *fromAt == "" || *toAt == "" {
			fmt.Fprintln(os.Stderr, "error: -from-at and -to-at must be given together")
			os.Exit(2)
		}
		runDoorToDoor(feed, *feedDir, *fromAt, *toAt, departAt, d, *kAccess, *maxWalk, *rounds, fpStrategy)
		return
	}

	if *from == "" || *to == "" {
		fmt.Fprintln(os.Stderr, "error: -from and -to are required (use -stops to list them)")
		flag.Usage()
		os.Exit(2)
	}

	origin, ok := feed.StopByID(strings.ToUpper(*from))
	if !ok {
		fmt.Fprintf(os.Stderr, "error: unknown origin stop %q\n", *from)
		os.Exit(2)
	}
	dest, ok := feed.StopByID(strings.ToUpper(*to))
	if !ok {
		fmt.Fprintf(os.Stderr, "error: unknown destination stop %q\n", *to)
		os.Exit(2)
	}
	q := raptor.Query{Origin: origin, Destination: dest, Departure: departAt, Day: d, MaxRounds: *rounds}
	rs := raptor.NewSearcher(feed)
	rs.SetFootpathStrategy(fpStrategy)
	res, err := rs.Search(q)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("feed %s  %d stops, %d trips, %d RAPTOR routes\n",
		feed.FeedVersion, stats.Stops, stats.Trips, stats.RaptorRoutes)
	fmt.Printf("%s -> %s, departing %s on a %s\n\n",
		feed.StopIDs[origin], feed.StopIDs[dest], departAt, d)

	if len(res.Journeys) == 0 {
		fmt.Println("no journey found")
	}
	for i, j := range res.Journeys {
		label := fmt.Sprintf("%d transfer", j.Transfers)
		if j.Transfers != 1 {
			label += "s"
		}
		fmt.Printf("option %d: depart %s, arrive %s (%s, %s)\n",
			i+1, j.Departure, j.Arrival, durStr(j.Arrival-j.Departure), label)
		for _, leg := range j.Legs {
			printLeg(feed, leg)
		}
		fmt.Println()
	}

	fmt.Printf("search: %d rounds, %d routes scanned, %d stops visited, %d boardings\n",
		res.Stats.Rounds, res.Stats.RoutesScanned, res.Stats.StopsVisited, res.Stats.TripBoardings)

	if *oracle {
		arr, ostats, err := tddijkstra.EarliestArrival(feed, tddijkstra.Query{
			Origin: origin, Destination: dest, Departure: departAt, Day: d,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "oracle error: %v\n", err)
			os.Exit(1)
		}
		best := gtfs.Invalid
		if f, ok := res.Fastest(); ok {
			best = f.Arrival
		}
		fmt.Printf("oracle: TD-Dijkstra arrival %s (%d nodes settled); RAPTOR best %s",
			arr, ostats.NodesSettled, best)
		if arr == best {
			fmt.Println("  AGREE")
		} else {
			fmt.Println("  *** DISAGREE ***")
			os.Exit(1)
		}
	}
}

func printLeg(feed *gtfs.Feed, leg raptor.Leg) {
	switch leg.Kind {
	case raptor.LegWalk:
		fmt.Printf("    walk  %s  %s -> %s  (%s)\n",
			durStr(leg.ArriveAt-leg.DepartAt),
			feed.StopIDs[leg.From], feed.StopIDs[leg.To],
			leg.DepartAt)
	default:
		t := feed.Trips[leg.Trip]
		// A metro trip has no train number and no meaningful service class,
		// so the verb carries the mode and the brackets hold only the fields
		// that actually have a value. Printing "[Cuffe Parade, metro]" after
		// the word "metro", or "[Churchgate, ]" for an empty class, states
		// nothing and reads like a bug.
		verb := "train"
		var tags []string
		if t.Mode == "metro" {
			verb = "metro"
		} else if t.ServiceClass != "" {
			tags = append(tags, t.ServiceClass)
		}
		if t.IsAC {
			tags = append(tags, "AC")
		}
		if t.LongDistance {
			tags = append(tags, "long-distance")
		}
		label := t.Headsign
		if t.TrainNumber != "" {
			label = t.TrainNumber + " " + label
		}
		if len(tags) > 0 {
			label += ", " + strings.Join(tags, ", ")
		}
		fmt.Printf("    %-5s %s  %s %s -> %s %s  [%s]\n",
			verb,
			durStr(leg.ArriveAt-leg.DepartAt),
			feed.StopIDs[leg.From], leg.DepartAt,
			feed.StopIDs[leg.To], leg.ArriveAt,
			label)
		if len(leg.Intermediate) > 0 {
			names := make([]string, 0, len(leg.Intermediate))
			for _, p := range leg.Intermediate {
				names = append(names, feed.StopIDs[p])
			}
			fmt.Printf("          via %d stops: %s\n", len(names), strings.Join(names, ", "))
		}
	}
}

func parseClock(s string) (gtfs.Seconds, error) {
	switch strings.Count(s, ":") {
	case 1:
		return gtfs.ParseTime(s + ":00")
	case 2:
		return gtfs.ParseTime(s)
	}
	return 0, fmt.Errorf("malformed time %q: want HH:MM", s)
}

func durStr(d gtfs.Seconds) string {
	m := int(d) / 60
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

// runDoorToDoor plans between two lat/lng points and prints the result.
func runDoorToDoor(
	feed *gtfs.Feed, feedDir, fromAt, toAt string,
	departAt gtfs.Seconds, day gtfs.Day, k int, maxWalkM float64, rounds int,
	fpStrategy raptor.FootpathStrategy,
) {
	graph, err := walk.Load(feedDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	// Same tolerance as the server: a station with no walkable street near it
	// should not stop every other journey from being planned. The warning says
	// which ones, so a thin patch of the walk graph is visible rather than
	// silently producing "no journey found" near those stations.
	planner, err := plan.NewPlannerWithOptions(feed, graph,
		plan.PlannerOptions{AllowPartialCoverage: true, Footpaths: fpStrategy})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if cov := planner.Coverage(); !cov.Complete() {
		fmt.Fprintf(os.Stderr, "warning: walk graph covers %d of %d stations (missing %v)\n",
			cov.Covered, cov.Total, cov.Uncovered)
	}
	origin, err := parsePoint(fromAt)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: origin: %v\n", err)
		os.Exit(2)
	}
	dest, err := parsePoint(toAt)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: destination: %v\n", err)
		os.Exit(2)
	}

	journeys, stats, err := planner.Plan(context.Background(), plan.AtPoint(origin), plan.AtPoint(dest), departAt, day, plan.Options{
		MaxAccessStations: k,
		MaxAccessMetres:   maxWalkM,
		MaxRounds:         rounds,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("walk graph: %d nodes, %d directed edges\n", graph.NumNodes(), graph.NumEdges())
	fmt.Printf("%.5f,%.5f -> %.5f,%.5f departing %s on a %s\n\n",
		origin.Lat, origin.Lon, dest.Lat, dest.Lon, departAt, day)

	if len(journeys) == 0 {
		fmt.Println("no journey found")
	}
	for i, j := range journeys {
		label := fmt.Sprintf("%d transfer", j.Transfers)
		if j.Transfers != 1 {
			label += "s"
		}
		fmt.Printf("option %d: depart %s, arrive %s (%s, %s, %s walking)\n",
			i+1, j.Departure, j.Arrival, durStr(j.Duration()), label, durStr(j.WalkSeconds))
		if j.DirectWalk != nil {
			fmt.Printf("    walk  %s  %.0f m, the whole way\n",
				durStr(j.DirectWalk.Seconds), j.DirectWalk.Metres)
		}
		if j.Access != nil {
			fmt.Printf("    walk  %s  origin -> %s (%.0f m)\n",
				durStr(j.Access.Seconds), feed.StopIDs[j.Access.Stop], j.Access.Metres)
		}
		if j.Transit != nil {
			for _, leg := range j.Transit.Legs {
				printLeg(feed, leg)
			}
		}
		if j.Egress != nil {
			fmt.Printf("    walk  %s  %s -> destination (%.0f m)\n",
				durStr(j.Egress.Seconds), feed.StopIDs[j.Egress.Stop], j.Egress.Metres)
		}
		fmt.Println()
	}

	fmt.Printf("first/last mile: %d + %d candidate stations, %d A* searches, %d walk nodes settled\n",
		stats.AccessCandidates, stats.EgressCandidates, stats.AccessSearches, stats.WalkNodesSettled)
	fmt.Printf("transit search: %d rounds, %d routes scanned, %d stops visited\n",
		stats.Raptor.Rounds, stats.Raptor.RoutesScanned, stats.Raptor.StopsVisited)
}

func parsePoint(s string) (plan.Point, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return plan.Point{}, fmt.Errorf("want lat,lng, got %q", s)
	}
	lat, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	if err != nil {
		return plan.Point{}, fmt.Errorf("bad latitude: %w", err)
	}
	lon, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err != nil {
		return plan.Point{}, fmt.Errorf("bad longitude: %w", err)
	}
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return plan.Point{}, fmt.Errorf("%.5f,%.5f is not a valid coordinate", lat, lon)
	}
	return plan.Point{Lat: lat, Lon: lon}, nil
}

// runServer loads the walking network and serves the HTTP API until the
// process is asked to stop.
func runServer(feed *gtfs.Feed, feedDir, addr, cors string, timeout time.Duration, fpStrategy raptor.FootpathStrategy, log *slog.Logger) {
	graph, err := walk.Load(feedDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	// The server starts even when the walking network is incomplete, so
	// station-to-station routing keeps working; /health reports the gap.
	planner, err := plan.NewPlannerWithOptions(feed, graph,
		plan.PlannerOptions{AllowPartialCoverage: true, Footpaths: fpStrategy})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if cov := planner.Coverage(); !cov.Complete() {
		log.Warn("walking network does not reach every station; "+
			"door-to-door routing will not work near them",
			"covered", cov.Covered, "total", cov.Total,
			"uncovered", len(cov.Uncovered))
		fmt.Printf("warning: walk graph covers %d of %d stations; run `make walkgraph`\n",
			cov.Covered, cov.Total)
	}

	srv := &http.Server{
		Addr:    addr,
		Handler: api.NewServer(planner, log, api.Options{RequestTimeout: timeout, CORSOrigin: cors}).Handler(),
		// Guards against a slow or stuck client holding a connection open.
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Shut down on SIGINT/SIGTERM so in-flight requests finish rather than
	// being cut off mid-response.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stop
		log.Info("shutting down")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Error("graceful shutdown failed", "error", err)
		}
	}()

	log.Info("listening",
		"addr", addr, "feed_version", feed.FeedVersion,
		"stops", feed.NumStops(), "walk_nodes", graph.NumNodes())
	fmt.Printf("lokal listening on %s  (GET /health, /stops, /route)\n", addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

// parseFootpathStrategy turns the -footpaths flag into a strategy.
//
// An unknown value is an error rather than a silent fall back to the default.
// Falling back would mean `-footpaths dijkstar` quietly benchmarked the
// closure and reported it as the Dijkstra, which is exactly the kind of result
// this project refuses to produce.
func parseFootpathStrategy(name string) (raptor.FootpathStrategy, error) {
	switch name {
	case "closure":
		return raptor.ClosureFootpaths, nil
	case "dijkstra":
		return raptor.DijkstraFootpaths, nil
	default:
		return 0, fmt.Errorf("unknown -footpaths %q: want closure or dijkstra", name)
	}
}

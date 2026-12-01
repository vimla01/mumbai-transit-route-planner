// Command lokal is a query tool for the Lokal routing engine.
//
// Phase 5 will put a REST API in front of the same engine; for now this is how
// a journey is inspected by hand.
//
//	lokal -from ANDHERI -to CSMT -depart 09:00 -day weekday
//	lokal -stops
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"

	"lokal/internal/gtfs"
	"lokal/internal/raptor"
	"lokal/internal/tddijkstra"
)

func main() {
	var (
		feedDir = flag.String("feed", "../data/gtfs", "directory holding the GTFS feed")
		from    = flag.String("from", "", "origin stop_id")
		to      = flag.String("to", "", "destination stop_id")
		depart  = flag.String("depart", "09:00", "departure time HH:MM")
		day     = flag.String("day", "weekday", "day of week, or weekday/weekend")
		rounds  = flag.Int("rounds", raptor.DefaultMaxRounds, "maximum trips per journey")
		list    = flag.Bool("stops", false, "list stop ids and exit")
		oracle  = flag.Bool("oracle", false, "also run time-dependent Dijkstra and compare")
		verbose = flag.Bool("v", false, "verbose logging")
	)
	flag.Parse()

	level := slog.LevelWarn
	if *verbose {
		level = slog.LevelInfo
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	feed, stats, err := gtfs.Load(*feedDir, log)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: loading feed from %s: %v\n", *feedDir, err)
		os.Exit(1)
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

	q := raptor.Query{Origin: origin, Destination: dest, Departure: departAt, Day: d, MaxRounds: *rounds}
	res, err := raptor.NewSearcher(feed).Search(q)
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
		extra := t.ServiceClass
		if t.IsAC {
			extra += ", AC"
		}
		if t.LongDistance {
			extra += ", long-distance"
		}
		fmt.Printf("    train %s  %s %s -> %s %s  [%s %s, %s]\n",
			durStr(leg.ArriveAt-leg.DepartAt),
			feed.StopIDs[leg.From], leg.DepartAt,
			feed.StopIDs[leg.To], leg.ArriveAt,
			t.TrainNumber, t.Headsign, extra)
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

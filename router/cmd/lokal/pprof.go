package main

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"runtime"
	"strings"
	"time"
)

// startPprof serves Go's profiling endpoints on their own listener.
//
// WHY A SEPARATE LISTENER, not a route on the API's chi router:
//
//  1. The API wraps every handler in http.TimeoutHandler (5s by default).
//     A CPU profile runs for 30s by design, so mounted there it would be
//     cut off every single time -- and the failure would look like a broken
//     profiler rather than a timeout.
//  2. The debug surface should not be reachable through the public router at
//     all. /debug/pprof/cmdline leaks the command line, and a profile is a
//     free CPU-burn endpoint for anyone who can reach it. Keeping it on its
//     own port means no CORS policy, middleware change or route typo can
//     expose it by accident.
//
// It is off unless -pprof is given, and binds to loopback unless explicitly
// told otherwise.
func startPprof(addr string, contention bool, log *slog.Logger) {
	// Contention profiles are OFF by default because they are not free: every
	// blocking event and a fraction of every mutex contention is recorded, so
	// turning them on perturbs the thing being measured. Capacity numbers
	// should be taken WITHOUT this flag, and contention data with it, as two
	// separate runs.
	if contention {
		// Sample a blocking event roughly once per 10us spent blocked, and one
		// mutex contention in five. Both are a compromise: rate 1 captures
		// everything and distorts the run badly.
		runtime.SetBlockProfileRate(10_000)
		runtime.SetMutexProfileFraction(5)
		log.Warn("block and mutex profiling enabled; throughput numbers from " +
			"this run are not comparable to a normal one")
	}

	// Registered on a private mux rather than relying on the side effect of
	// importing net/http/pprof, which silently installs these on
	// http.DefaultServeMux -- a global this process should not depend on.
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)

	if !isLoopback(addr) {
		log.Warn("pprof is bound to a non-loopback address; "+
			"anyone who can reach it can read the command line and burn CPU",
			"addr", addr)
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		// Deliberately NO WriteTimeout: a CPU profile holds the response open
		// for its full duration, and a write deadline would truncate it.
	}
	go func() {
		log.Info("pprof listening", "addr", addr)
		fmt.Printf("pprof on http://%s/debug/pprof/\n", addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "warning: pprof server stopped: %v\n", err)
		}
	}()
}

// isLoopback reports whether addr binds only to the local machine. A bare
// ":6060" listens on every interface, which is the case worth warning about.
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = strings.TrimSuffix(addr, ":")
	}
	if host == "" {
		return false // ":6060" means all interfaces
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

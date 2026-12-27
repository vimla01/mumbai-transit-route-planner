# Lokal routing engine.
#
# WHAT IS AND IS NOT IN THE IMAGE
# The engine only. The GTFS feed is NOT baked in, and this is a licensing
# decision rather than a size one: the timetable is derived from a proprietary
# source (see docs/DATA_SOURCES.md), so it is gitignored and it does not go
# into a distributable image either. Mount it at run time:
#
#   docker build -t lokal .
#   docker run --rm -p 8080:8080 -v "$PWD/data/gtfs:/feed:ro" lokal
#
# An image with no feed fails loudly on startup, which is the behaviour the
# whole project asks for -- missing data must never be quietly filled in.

# ---- build ----
# Pinned to the minor version in router/go.mod. Alpine because the build needs
# nothing but the toolchain; the result is static anyway.
FROM golang:1.24-alpine AS build

WORKDIR /src

# Dependencies first, as their own layer: go.mod and go.sum change far less
# often than the source, so an edit to a .go file does not re-download chi.
COPY router/go.mod router/go.sum ./
RUN go mod download

COPY router/ ./

# A static binary, so the final stage needs no libc at all.
#   -trimpath    keeps build-machine paths out of the binary
#   -ldflags -s -w  drops the symbol table and DWARF; roughly halves the size
# Tests are not run here. CI runs them, and a Dockerfile that runs tests makes
# every image build pay for them while giving a worse failure report.
ENV CGO_ENABLED=0
RUN go build -trimpath -ldflags="-s -w" -o /out/lokal ./cmd/lokal

# ---- run ----
# Distroless static: no shell, no package manager, no libc. Nothing to pivot to
# if the process is ever compromised, and nothing to patch for CVEs in utilities
# the engine never calls.
#
# The cost is that `docker exec` into a running container gives you nothing.
# That is the intended trade: the engine is a single stateless process whose
# only state is a read-only feed, so there is nothing to poke at inside it that
# logs and /health do not already expose.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/lokal /usr/local/bin/lokal

# The feed is mounted here. Declared so that running without -v still produces
# a clear "no feed" error rather than a confusing path.
VOLUME ["/feed"]

EXPOSE 8080

# Already nonroot via the base image tag; stated explicitly so that changing
# the base cannot silently promote the process to root.
USER nonroot:nonroot

ENTRYPOINT ["/usr/local/bin/lokal"]
# -serve and the feed path are the defaults; -addr and -cors are the two a
# deployment normally overrides, e.g.
#   docker run ... lokal -serve -feed /feed -addr :8080 -cors https://example.org
CMD ["-serve", "-feed", "/feed", "-addr", ":8080"]

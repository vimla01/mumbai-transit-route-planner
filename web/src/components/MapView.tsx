import { useEffect, useRef } from "react";
import L from "leaflet";
import type { Journey, Stop } from "../lib/api";
import { WALK_COLOUR, lineColour, lineName } from "../lib/lines";
import { clock, metres, stopLabel } from "../lib/format";

export type PickTarget = "from" | "to" | null;

interface Props {
  stops: Stop[];
  journey: Journey | null;
  from: L.LatLngLiteral | null;
  to: L.LatLngLiteral | null;
  picking: PickTarget;
  onPick: (point: L.LatLngLiteral) => void;
  onPickStop: (stop: Stop) => void;
}

const MUMBAI_CENTRE: L.LatLngTuple = [19.05, 72.88];

/** MapView drives Leaflet directly rather than through a React binding.
 *
 * WHY: Leaflet owns its own DOM and mutates it imperatively, which is exactly
 * what React is built to avoid. A binding library reconciles the two, at the
 * cost of a dependency whose version has to track React's. Here the surface is
 * small — a tile layer, some circles and some polylines — so the map lives in
 * a ref, created once, and effects push changes into it. Each effect owns one
 * layer group and clears it on re-run, which is what keeps repeated searches
 * from piling up stale polylines.
 */
export function MapView({
  stops,
  journey,
  from,
  to,
  picking,
  onPick,
  onPickStop,
}: Props) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const mapRef = useRef<L.Map | null>(null);
  const stopLayer = useRef<L.LayerGroup | null>(null);
  const journeyLayer = useRef<L.LayerGroup | null>(null);
  const endpointLayer = useRef<L.LayerGroup | null>(null);
  // The click handler is re-created on every render because it closes over
  // `picking`; keeping it in a ref lets the map keep one stable listener.
  const pickRef = useRef(onPick);
  pickRef.current = onPick;
  // Same treatment for onPickStop, and for a second reason beyond stability:
  // it is a dependency of the station effect below, and it changes whenever
  // `picking`, `from` or `to` change. Left in the dependency list it cleared
  // and rebuilt all 191 circle markers on every single pick.
  const pickStopRef = useRef(onPickStop);
  pickStopRef.current = onPickStop;

  useEffect(() => {
    if (mapRef.current || !containerRef.current) return;
    const map = L.map(containerRef.current, {
      center: MUMBAI_CENTRE,
      zoom: 11,
      zoomControl: true,
    });
    L.tileLayer("https://tile.openstreetmap.org/{z}/{x}/{y}.png", {
      maxZoom: 19,
      attribution:
        '&copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a> contributors',
    }).addTo(map);

    stopLayer.current = L.layerGroup().addTo(map);
    journeyLayer.current = L.layerGroup().addTo(map);
    endpointLayer.current = L.layerGroup().addTo(map);

    map.on("click", (e: L.LeafletMouseEvent) => {
      pickRef.current({ lat: e.latlng.lat, lng: e.latlng.lng });
    });

    mapRef.current = map;
    return () => {
      map.remove();
      mapRef.current = null;
    };
  }, []);

  // Cursor feedback: the map is only clickable while a field is waiting.
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    el.style.cursor = picking ? "crosshair" : "";
  }, [picking]);

  // Stations.
  useEffect(() => {
    const layer = stopLayer.current;
    if (!layer) return;
    layer.clearLayers();
    for (const s of stops) {
      L.circleMarker([s.lat, s.lon], {
        radius: 4,
        weight: 1,
        color: "#5b6472",
        fillColor: "#ffffff",
        fillOpacity: 1,
      })
        .bindTooltip(stopLabel(s.id), { direction: "top" })
        .on("click", (e) => {
          // Stop the map's own click handler from also firing, or clicking a
          // station would set a bare coordinate instead of the station.
          L.DomEvent.stopPropagation(e);
          pickStopRef.current(s);
        })
        .addTo(layer);
    }
    // Only `stops` -- the handler comes from a ref, so changing it no longer
    // rebuilds the markers.
  }, [stops]);

  // Origin and destination markers.
  useEffect(() => {
    const layer = endpointLayer.current;
    if (!layer) return;
    layer.clearLayers();
    const pin = (p: L.LatLngLiteral, label: string, colour: string) =>
      L.circleMarker([p.lat, p.lng], {
        radius: 8,
        weight: 3,
        color: colour,
        fillColor: "#ffffff",
        fillOpacity: 1,
      })
        .bindTooltip(label, { permanent: false, direction: "top" })
        .addTo(layer);
    if (from) pin(from, "From", "#1a7f37");
    if (to) pin(to, "To", "#cf222e");
  }, [from, to]);

  // The selected journey.
  useEffect(() => {
    const map = mapRef.current;
    const layer = journeyLayer.current;
    if (!map || !layer) return;
    layer.clearLayers();
    if (!journey) return;

    const byId = new Map(stops.map((s) => [s.id, s]));
    const bounds: L.LatLngTuple[] = [];

    for (const leg of journey.legs) {
      // A ride leg is drawn through its intermediate stations, so the line
      // follows the railway rather than cutting across the city.
      const points: L.LatLngTuple[] = [[leg.from.lat, leg.from.lon]];
      for (const id of leg.intermediate ?? []) {
        const s = byId.get(id);
        if (s) points.push([s.lat, s.lon]);
      }
      points.push([leg.to.lat, leg.to.lon]);
      bounds.push(...points);

      const isWalk = leg.kind === "walk";
      L.polyline(points, {
        color: isWalk ? WALK_COLOUR : lineColour(leg.line),
        weight: isWalk ? 3 : 5,
        opacity: isWalk ? 0.85 : 0.9,
        dashArray: isWalk ? "2 8" : undefined,
        lineCap: "round",
      })
        .bindTooltip(legTooltip(leg), { sticky: true })
        .addTo(layer);

      // Mark where a change happens, which is the part of a journey people
      // most need to see on a map.
      if (!isWalk) {
        for (const end of [leg.from, leg.to]) {
          L.circleMarker([end.lat, end.lon], {
            radius: 5,
            weight: 3,
            color: lineColour(leg.line),
            fillColor: "#ffffff",
            fillOpacity: 1,
          }).addTo(layer);
        }
      }
    }

    if (bounds.length > 0) {
      map.fitBounds(L.latLngBounds(bounds), { padding: [48, 48] });
    }
  }, [journey, stops]);

  // role="region" is load-bearing, not decoration. Leaflet puts tabindex="0"
  // on its container, so a keyboard user lands here -- and a bare <div> maps
  // to role=generic, where ARIA does not support aria-label at all. The label
  // was being ignored, leaving a focusable element with no name and no role
  // (WCAG 4.1.2). A landmark role makes the label count and lets screen-reader
  // users jump to the map directly.
  //
  // Not role="application": that tells assistive technology to pass every
  // keystroke through to the widget, which would cost more than it buys when
  // every endpoint is also reachable from the station combobox.
  return (
    <div
      ref={containerRef}
      className="map"
      role="region"
      aria-label="Journey map"
    />
  );
}

/** The text shown when hovering a leg on the map.
 *
 * Exported for testing: the metro/suburban branch and the train_number ->
 * trip_id fallback are exactly the kind of quiet wrong-ness that a rendered
 * map will not show you.
 */
export function legTooltip(leg: Journey["legs"][number]): string {
  if (leg.kind === "walk") {
    const d = leg.metres ? ` · ${metres(leg.metres)}` : "";
    return `Walk${d} · ${clock(leg.depart)}–${clock(leg.arrive)}`;
  }
  // A metro trip has no train number, and falling back to trip_id would show
  // the traveller an internal id like "MM3WD-44". Its headsign is the useful
  // thing, and it is what the station signage actually says.
  const detail =
    leg.mode === "metro"
      ? leg.headsign
        ? `towards ${leg.headsign}`
        : "metro"
      : [leg.service_class, leg.train_number || leg.trip_id]
          .filter(Boolean)
          .join(" ");
  return `${lineName(leg.line)} ${detail} · ${clock(leg.depart)}–${clock(leg.arrive)}`
    .replace(/\s+/g, " ")
    .trim();
}

// Types mirror the Go DTOs in router/internal/api. They are written out by
// hand rather than generated: the API is small, and a hand-written type is a
// place to record what a field MEANS, which a generator cannot do.

export interface Place {
  stop_id?: string;
  name?: string;
  lat: number;
  lon: number;
}

export interface Leg {
  kind: "walk" | "ride";
  from: Place;
  to: Place;
  /** GTFS clock time; hours may exceed 23 for a journey past midnight. */
  depart: string;
  arrive: string;
  seconds: number;
  metres?: number;
  trip_id?: string;
  train_number?: string;
  route_id?: string;
  /** Line code: W, C, H, T or U. */
  line?: string;
  service_class?: string;
  /** "metro" or "suburban"; absent on walk legs. */
  mode?: string;
  headsign?: string;
  air_conditioned?: boolean;
  /** Stations passed through without changing. */
  intermediate?: string[];
}

export interface Journey {
  depart: string;
  arrive: string;
  seconds: number;
  transfers: number;
  trips: number;
  walk_seconds: number;
  legs: Leg[];
}

export interface RouteResponse {
  query: { from: Place; to: Place; depart: string; day: string };
  count: number;
  journeys: Journey[];
  stats: Record<string, number>;
  note?: string;
}

export interface Stop {
  id: string;
  name: string;
  lat: number;
  lon: number;
}

export interface Health {
  status: string;
  feed_version: string;
  stops: number;
  trips: number;
  raptor_routes: number;
  walk_nodes: number;
  walk_edges: number;
  /** "current" | "expiring_soon" | "expired" | "not_yet_started" | "unknown". */
  feed_status?: string;
  /** Last day the timetable claims to be good for, YYYY-MM-DD. */
  feed_end_date?: string;
  /** Whole days left, counting today. Negative once expired. */
  feed_days_remaining?: number;
}

/** What to tell the user about the timetable's age, or null when it is fine.
 *
 * Kept here, next to the type it reads, because it is a rule about the data
 * rather than about the layout -- and because being wrong about it is silent,
 * which is the test-worthiness bar the rest of this file is held to.
 */
export function feedWarning(h: Health | null): string | null {
  if (!h || !h.feed_status) return null;
  const until = h.feed_end_date ?? "its end date";
  const days = h.feed_days_remaining;
  switch (h.feed_status) {
    case "expired":
      return `This timetable expired on ${until}. Journeys are still planned from it, but services may have changed since.`;
    case "not_yet_started":
      return `This timetable does not take effect until ${until}. Journeys shown are for a schedule that is not running yet.`;
    case "expiring_soon":
      // Only worth saying once it is nearly out. "Valid for 300 more days" is
      // noise, and noise is what teaches people to ignore the banner that
      // matters.
      return days !== undefined && days >= 0
        ? `This timetable expires on ${until}, in ${days} day${days === 1 ? "" : "s"}.`
        : `This timetable expires on ${until}.`;
    default:
      return null;
  }
}

/** The engine's own error shape. `code` is stable; `message` may be reworded. */
export interface ApiErrorBody {
  error: { code: string; message: string; field?: string; request_id?: string };
}

export class ApiError extends Error {
  code: string;
  field?: string;
  requestId?: string;

  constructor(body: ApiErrorBody["error"], status: number) {
    super(body.message || `request failed with status ${status}`);
    this.name = "ApiError";
    this.code = body.code;
    this.field = body.field;
    this.requestId = body.request_id;
  }
}

// In development Vite proxies /api to the Go server, so the browser sees one
// origin and no CORS is needed. A deployment can point elsewhere with
// VITE_API_URL.
const BASE = import.meta.env.VITE_API_URL ?? "/api";

async function get<T>(path: string, signal?: AbortSignal): Promise<T> {
  let res: Response;
  try {
    res = await fetch(`${BASE}${path}`, { signal });
  } catch (err) {
    if ((err as Error).name === "AbortError") throw err;
    throw new Error(
      "Cannot reach the routing engine. Is it running? Try `make serve`.",
    );
  }
  if (!res.ok) {
    let body: ApiErrorBody | undefined;
    try {
      body = (await res.json()) as ApiErrorBody;
    } catch {
      throw new Error(`Request failed with status ${res.status}`);
    }
    throw new ApiError(body.error, res.status);
  }
  return (await res.json()) as T;
}

export const api = {
  health: (signal?: AbortSignal) => get<Health>("/health", signal),
  stops: (signal?: AbortSignal) =>
    get<{ count: number; stops: Stop[] }>("/stops", signal),
  route: (
    params: {
      from: string;
      to: string;
      depart: string;
      day: string;
      maxWalk?: number;
      /** Longest single walking transfer, in metres. 0 disables the budget. */
      maxTransferWalk?: number;
    },
    signal?: AbortSignal,
  ) => {
    const q = new URLSearchParams({
      from: params.from,
      to: params.to,
      depart: params.depart,
      day: params.day,
    });
    if (params.maxWalk) q.set("max_walk", String(params.maxWalk));
    // Compared against undefined, not for truthiness: 0 is a real value here
    // and means "no budget", which is the opposite of "unset".
    if (params.maxTransferWalk !== undefined) {
      q.set("max_transfer_walk", String(params.maxTransferWalk));
    }
    return get<RouteResponse>(`/route?${q}`, signal);
  },
};

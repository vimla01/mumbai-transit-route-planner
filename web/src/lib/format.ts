/** Formatting helpers for GTFS clock values.
 *
 * GTFS times can exceed 24:00:00 — a train leaving at 23:58 and arriving at
 * 01:40 arrives at "25:40:00" on the same service day. Rendering that raw
 * would confuse, so hours past midnight are shown as the wall-clock time with
 * a marker rather than silently wrapped.
 */
export function clock(gtfsTime: string): string {
  const [h, m] = gtfsTime.split(":");
  const hours = Number(h);
  // The minute part is checked as well as the hour because Number("") is 0,
  // not NaN -- so an empty string sails past a NaN guard and renders as
  // "00:undefined". Anything this cannot read is returned untouched.
  if (m === undefined || Number.isNaN(hours)) return gtfsTime;
  if (hours >= 24) return `${String(hours - 24).padStart(2, "0")}:${m}⁺`;
  return `${String(hours).padStart(2, "0")}:${m}`;
}

/** True when this time falls after midnight on the service day. */
export function isNextDay(gtfsTime: string): boolean {
  return Number(gtfsTime.split(":")[0]) >= 24;
}

export function duration(seconds: number): string {
  const mins = Math.round(seconds / 60);
  if (mins < 60) return `${mins} min`;
  const h = Math.floor(mins / 60);
  const m = mins % 60;
  return m === 0 ? `${h} h` : `${h} h ${m} min`;
}

export function metres(m?: number): string {
  if (!m) return "";
  return m < 1000 ? `${Math.round(m)} m` : `${(m / 1000).toFixed(1)} km`;
}

/** Title-cases a STOP_ID for display: MAHIM_JN -> Mahim Jn. */
export function stopLabel(id: string): string {
  return id
    .split("_")
    .map((w) => w.charAt(0) + w.slice(1).toLowerCase())
    .join(" ");
}

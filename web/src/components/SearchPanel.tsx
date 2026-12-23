import { useMemo, useState } from "react";
import type { Stop } from "../lib/api";
import { stopLabel } from "../lib/format";
import type { PickTarget } from "./MapView";

export interface EndpointValue {
  /** What the user typed or picked, as the API wants it: a stop id or "lat,lng". */
  value: string;
  /** What to show them. */
  label: string;
}

interface Props {
  stops: Stop[];
  from: EndpointValue | null;
  to: EndpointValue | null;
  depart: string;
  day: string;
  picking: PickTarget;
  busy: boolean;
  onChangeEndpoint: (which: "from" | "to", v: EndpointValue | null) => void;
  onPickOnMap: (which: PickTarget) => void;
  onChangeDepart: (v: string) => void;
  onChangeDay: (v: string) => void;
  onSwap: () => void;
  onSubmit: () => void;
}

const DAYS = [
  { value: "weekday", label: "Weekday" },
  { value: "saturday", label: "Saturday" },
  { value: "sunday", label: "Sunday" },
];

export function SearchPanel(props: Props) {
  return (
    <form
      className="panel"
      onSubmit={(e) => {
        e.preventDefault();
        props.onSubmit();
      }}
    >
      <div className="endpoints">
        <StationField
          id="from"
          label="From"
          stops={props.stops}
          value={props.from}
          picking={props.picking === "from"}
          onChange={(v) => props.onChangeEndpoint("from", v)}
          onPickOnMap={() => props.onPickOnMap(props.picking === "from" ? null : "from")}
        />
        <button
          type="button"
          className="swap"
          onClick={props.onSwap}
          aria-label="Swap origin and destination"
          title="Swap"
        >
          ⇅
        </button>
        <StationField
          id="to"
          label="To"
          stops={props.stops}
          value={props.to}
          picking={props.picking === "to"}
          onChange={(v) => props.onChangeEndpoint("to", v)}
          onPickOnMap={() => props.onPickOnMap(props.picking === "to" ? null : "to")}
        />
      </div>

      <div className="when">
        <label className="field">
          <span>Departing</span>
          <input
            type="time"
            value={props.depart}
            onChange={(e) => props.onChangeDepart(e.target.value)}
            required
          />
        </label>
        <label className="field">
          <span>Day</span>
          <select value={props.day} onChange={(e) => props.onChangeDay(e.target.value)}>
            {DAYS.map((d) => (
              <option key={d.value} value={d.value}>
                {d.label}
              </option>
            ))}
          </select>
        </label>
      </div>

      <button className="go" type="submit" disabled={props.busy || !props.from || !props.to}>
        {props.busy ? "Searching…" : "Find journeys"}
      </button>

      {props.day === "sunday" && (
        <p className="hint">
          This feed has no Sunday timetable. The railways publish a different
          one, and deriving it would mean inventing departures, so Sunday
          returns nothing rather than something plausible and wrong.
        </p>
      )}
    </form>
  );
}

interface FieldProps {
  id: string;
  label: string;
  stops: Stop[];
  value: EndpointValue | null;
  picking: boolean;
  onChange: (v: EndpointValue | null) => void;
  onPickOnMap: () => void;
}

/** A station box that also accepts a raw coordinate.
 *
 * A plain <datalist> would be less code, but it cannot show a station that the
 * user has not started typing, and it gives no control over match order. With
 * 123 stations an open list of prefix matches is both fast and more useful.
 */
function StationField({ id, label, stops, value, picking, onChange, onPickOnMap }: FieldProps) {
  const [text, setText] = useState("");
  const [open, setOpen] = useState(false);

  const matches = useMemo(() => {
    const q = text.trim().toLowerCase();
    if (!q) return [];
    const starts: Stop[] = [];
    const contains: Stop[] = [];
    for (const s of stops) {
      const name = stopLabel(s.id).toLowerCase();
      if (name.startsWith(q)) starts.push(s);
      else if (name.includes(q)) contains.push(s);
    }
    // Prefix matches first: typing "da" should offer Dadar before Khandeshwar.
    return [...starts, ...contains].slice(0, 8);
  }, [text, stops]);

  const shown = value && !open ? value.label : text;

  return (
    <div className="field station">
      <label htmlFor={id}>{label}</label>
      <div className="station-row">
        <input
          id={id}
          autoComplete="off"
          placeholder="Station name, or click the map"
          value={shown}
          onChange={(e) => {
            setText(e.target.value);
            setOpen(true);
            if (value) onChange(null);
          }}
          onFocus={() => setOpen(true)}
          onBlur={() => window.setTimeout(() => setOpen(false), 120)}
        />
        <button
          type="button"
          className={picking ? "pick active" : "pick"}
          onClick={onPickOnMap}
          title="Pick on the map"
          aria-pressed={picking}
        >
          ⌖
        </button>
      </div>
      {value && !open && <span className="chip">{value.value}</span>}
      {open && matches.length > 0 && (
        <ul className="suggestions">
          {matches.map((s) => (
            <li key={s.id}>
              <button
                type="button"
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => {
                  onChange({ value: s.id, label: stopLabel(s.id) });
                  setText("");
                  setOpen(false);
                }}
              >
                {stopLabel(s.id)}
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

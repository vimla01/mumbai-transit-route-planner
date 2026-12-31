import type { Journey, Leg } from "../lib/api";
import { lineColour, lineName, textOn } from "../lib/lines";
import { clock, duration, isNextDay, metres, stopLabel } from "../lib/format";

interface Props {
  journeys: Journey[];
  selected: number;
  onSelect: (i: number) => void;
}

/** Labels the Pareto set.
 *
 * The engine returns options that are each best at something: no option is
 * beaten on BOTH arrival time and number of changes. Showing them as an
 * unlabelled list leaves the user to work out why there is more than one, so
 * the two ends of the trade-off are named.
 */
function paretoLabel(journeys: Journey[], i: number): string | null {
  if (journeys.length < 2) return null;
  const fastest = journeys.reduce((a, b) => (b.seconds < a.seconds ? b : a));
  const fewest = journeys.reduce((a, b) => (b.transfers < a.transfers ? b : a));
  if (journeys[i] === fastest) return "Fastest";
  if (journeys[i] === fewest) return "Fewest changes";
  return null;
}

/** One journey: a button that selects it, and the legs it expands to show.
 *
 * WHY THE LEG LIST IS A SIBLING OF THE BUTTON AND NOT INSIDE IT
 * It used to be inside. That was three bugs at once:
 *
 *   1. `<button>` takes phrasing content. An `<ol>` is flow content and the
 *      `<details>` disclosures are INTERACTIVE content, which a button may
 *      never contain. Invalid HTML, and a nested interactive control is a
 *      WCAG 4.1.2 failure in its own right.
 *   2. A control's accessible name is computed by walking its descendants and
 *      joining their text. With the legs inside, the button announced itself
 *      with the entire itinerary -- measured at 232 characters, every
 *      intermediate station included. That is the control's NAME, not its
 *      content: a screen reader reads all of it on focus, every time.
 *   3. Clicking "3 stops on the way" bubbled to the button, so opening a
 *      disclosure also fired onSelect.
 *
 * Moving it out fixes all three. The `<li>` becomes the card (see index.css)
 * so the border still wraps both parts.
 */
export function JourneyList({ journeys, selected, onSelect }: Props) {
  return (
    <ul className="journeys">
      {journeys.map((j, i) => {
        const tag = paretoLabel(journeys, i);
        const open = i === selected;
        const legsId = `journey-legs-${i}`;
        return (
          <li key={i} className={open ? "journey-card selected" : "journey-card"}>
            <button
              className="journey"
              onClick={() => onSelect(i)}
              aria-current={open}
              // The button both selects the journey and reveals its legs, so
              // it is a disclosure as well as a choice. aria-controls can name
              // the list because the list is always in the DOM and merely
              // hidden -- the same reason the combobox keeps its listbox
              // mounted (see SearchPanel.tsx).
              aria-expanded={open}
              aria-controls={legsId}
            >
              <div className="journey-head">
                <span className="times">
                  {clock(j.depart)} → {clock(j.arrive)}
                  {isNextDay(j.arrive) && <span className="nextday" title="Arrives after midnight">+1</span>}
                </span>{" "}
                <span className="dur">{duration(j.seconds)}</span>
              </div>
              {/* The `{" "}` separators are not cosmetic: JSX drops whitespace
                  that spans a newline, so without them these spans are
                  adjacent in the DOM and the accessible name reads
                  "Fastest1 change5 min walking". Flex layout ignores
                  whitespace-only text nodes, so nothing moves on screen. */}
              <div className="journey-meta">
                {tag && <span className="tag">{tag}</span>}{" "}
                <span>
                  {j.transfers} {j.transfers === 1 ? "change" : "changes"}
                </span>{" "}
                {j.walk_seconds > 0 && <span>{duration(j.walk_seconds)} walking</span>}
              </div>
              <div className="ribbon">
                {j.legs.map((leg, k) => (
                  <span
                    key={k}
                    className={leg.kind === "walk" ? "seg walk" : "seg"}
                    style={{
                      flexGrow: Math.max(leg.seconds, 60),
                      background: leg.kind === "walk" ? undefined : lineColour(leg.line),
                    }}
                    title={
                      leg.kind === "walk"
                        // Duration first, because it is the only thing every
                        // walk leg has. Transfer walks come from footpaths,
                        // which the engine stores as seconds and not metres,
                        // so `Walk ${metres(...)}` left the longest walk in
                        // the journey with an empty tooltip.
                        ? `Walk ${duration(leg.seconds)}${
                            leg.metres ? ` · ${metres(leg.metres)}` : ""
                          }`
                        : `${lineName(leg.line)} ${
                            leg.mode === "metro" ? "metro" : leg.service_class ?? ""
                          }`.trim()
                    }
                  />
                ))}
              </div>
            </button>
            <LegList id={legsId} legs={j.legs} hidden={!open} />
          </li>
        );
      })}
    </ul>
  );
}

function LegList({ id, legs, hidden }: { id: string; legs: Leg[]; hidden: boolean }) {
  return (
    <ol className="legs" id={id} hidden={hidden}>
      {legs.map((leg, i) => (
        <li key={i} className={leg.kind}>
          {leg.kind === "walk" ? (
            <>
              <div className="leg-main">
                <span className="leg-kind">Walk</span>
                <span className="leg-where">
                  {leg.from.stop_id ? stopLabel(leg.from.stop_id) : "your location"} →{" "}
                  {leg.to.stop_id ? stopLabel(leg.to.stop_id) : "your destination"}
                </span>
              </div>
              <div className="leg-sub">
                {duration(leg.seconds)}
                {leg.metres ? ` · ${metres(leg.metres)}` : ""}
              </div>
            </>
          ) : (
            <>
              <div className="leg-main">
                <span
                  className="leg-line"
                  style={{
                    background: lineColour(leg.line),
                    color: textOn(lineColour(leg.line)),
                  }}
                >
                  {lineName(leg.line)}
                </span>
                <span className="leg-where">
                  {stopLabel(leg.from.stop_id ?? "")} {clock(leg.depart)} →{" "}
                  {stopLabel(leg.to.stop_id ?? "")} {clock(leg.arrive)}
                </span>
              </div>
              <div className="leg-sub">
                {leg.mode === "metro" ? "Metro" : leg.service_class}
                {leg.air_conditioned ? " · AC" : ""}
                {leg.train_number ? ` · train ${leg.train_number}` : ""}
                {leg.headsign ? ` · towards ${leg.headsign}` : ""}
              </div>
              {leg.intermediate && leg.intermediate.length > 0 && (
                <details className="stops">
                  <summary>
                    {leg.intermediate.length}{" "}
                    {leg.intermediate.length === 1 ? "stop" : "stops"} on the way
                  </summary>
                  <p>{leg.intermediate.map((s) => stopLabel(s)).join(" · ")}</p>
                </details>
              )}
            </>
          )}
        </li>
      ))}
    </ol>
  );
}

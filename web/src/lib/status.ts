/** What the live region announces after a search.
 *
 * WHY THIS IS A FUNCTION AND NOT AN EXPRESSION IN THE JSX
 * It was an expression, and it had a hole in it: when a search came back with
 * no journeys it evaluated to the empty string. The server always sends a
 * `note` explaining why ("no journey found; try a later departure..."), but
 * that note renders in a plain <p> with no role, so it is never announced.
 *
 * The result was that a screen-reader user heard "Searching" and then nothing
 * at all -- indistinguishable from the search having silently failed, while
 * the explanation sat on screen for everybody else to read.
 *
 * Pulled out here so the cases can be enumerated and tested. The component
 * layer is thin; the silent failures live in decisions like this one.
 */
export function searchStatus(
  busy: boolean,
  count: number,
  note: string | null,
): string {
  if (busy) return "Searching";

  // No journeys: the note IS the result, so it is what gets announced.
  // Without a note nothing has been searched yet, and announcing anything
  // would be announcing the page's initial state.
  if (count === 0) return note ?? "";

  const found = `${count} journey${count === 1 ? "" : "s"} found`;
  // A note alongside results explains why they break the walking budget. It
  // is secondary to the count, so it follows it rather than replacing it.
  return note ? `${found}. ${note}` : found;
}

/** Keyboard behaviour for the station combobox.
 *
 * WHY THIS IS A SEPARATE, PURE MODULE
 * The station field is an ARIA combobox: a text input with a popup listbox.
 * Its keyboard rules are fiddly, easy to get subtly wrong, and invisible to
 * anyone testing with a mouse -- which is to say exactly the kind of logic
 * this project puts in a pure function and tests, like the GTFS clock and the
 * contrast rule. The component keeps the DOM; this keeps the decisions.
 *
 * The rules follow the WAI-ARIA Authoring Practices combobox pattern. Where
 * the pattern leaves a choice open, the choice taken is written down below
 * rather than left to be inferred from the code.
 */

export interface ComboboxState {
  /** Whether the popup listbox is showing. */
  open: boolean;
  /** Index of the visually highlighted option, or -1 for none. */
  active: number;
}

export const CLOSED: ComboboxState = { open: false, active: -1 };

export interface KeyResult {
  state: ComboboxState;
  /** Commit the active option. Only ever true when one is active. */
  select: boolean;
  /**
   * Whether the component should call preventDefault().
   *
   * This is returned rather than decided in the component because it is part
   * of the behaviour, not a detail of it: an un-prevented ArrowDown scrolls
   * the page out from under the list, and an un-prevented Enter submits the
   * form instead of choosing the station under the cursor.
   */
  preventDefault: boolean;
}

/** Nothing happened: keep the state, let the browser do whatever it does. */
function ignore(state: ComboboxState): KeyResult {
  return { state, select: false, preventDefault: false };
}

/** Open (or stay open) with `active` highlighted. */
function move(active: number): KeyResult {
  return { state: { open: true, active }, select: false, preventDefault: true };
}

/**
 * Wrap an index into [0, count).
 *
 * Wrapping is optional in the ARIA pattern. It is on here because the list is
 * at most eight entries: at that length wrapping is a convenience, and the
 * alternative -- stopping dead at the ends -- reads as the key being broken.
 */
function wrap(i: number, count: number): number {
  return ((i % count) + count) % count;
}

/**
 * Decide what a keypress does.
 *
 * `count` is how many options are currently listed. It is passed in rather
 * than held in the state because the list is derived from what the user has
 * typed and changes under the cursor as they type.
 */
export function onKey(key: string, state: ComboboxState, count: number): KeyResult {
  // With nothing to choose from, every navigation key is a no-op. Opening an
  // empty listbox would announce "0 options" to a screen reader and show an
  // empty box to everyone else.
  const empty = count <= 0;

  switch (key) {
    case "ArrowDown":
      if (empty) return ignore(state);
      // Closed: open at the top rather than at the remembered position. The
      // list has usually changed since it was last open, so a remembered
      // index would point at a different station.
      if (!state.open) return move(0);
      return move(wrap(state.active + 1, count));

    case "ArrowUp":
      if (empty) return ignore(state);
      // Opening upwards lands on the last entry, which is what makes ArrowUp
      // from closed useful at all rather than a slower ArrowDown.
      //
      // `active < 0` is the same case wearing different clothes: open, but
      // nothing highlighted, which is where typing leaves it. It is handled
      // explicitly because wrap() gets it wrong -- wrap(-1 - 1, 5) is 3, not
      // 4, so stepping back from "nothing" would skip the last option.
      if (!state.open || state.active < 0) return move(count - 1);
      return move(wrap(state.active - 1, count));

    case "Home":
      if (empty || !state.open) return ignore(state);
      return move(0);

    case "End":
      if (empty || !state.open) return ignore(state);
      return move(count - 1);

    case "Enter":
      // Only swallow Enter when it has something to commit. Otherwise it must
      // fall through to the form, so that typing a station and pressing Enter
      // searches instead of doing nothing.
      if (!state.open || state.active < 0 || empty) return ignore(state);
      return { state: CLOSED, select: true, preventDefault: true };

    case "Escape":
      // preventDefault only while open: on some browsers a bare Escape in a
      // text input clears it, which is a reasonable thing to let through once
      // there is no popup to dismiss.
      if (!state.open) return ignore(state);
      return { state: CLOSED, select: false, preventDefault: true };

    case "Tab":
      // Never prevented: Tab must keep moving focus. The popup closes because
      // a listbox that outlives the focus that opened it is a ghost.
      return { state: CLOSED, select: false, preventDefault: false };

    default:
      return ignore(state);
  }
}

/**
 * Re-point the highlight after the option list changes.
 *
 * Typing narrows the list under the cursor. Leaving `active` where it was
 * would silently move the highlight to a different station, so Enter would
 * commit something the user never looked at. Dropping to -1 is the safe
 * reading: nothing is chosen until it is chosen again.
 */
export function reconcile(state: ComboboxState, count: number): ComboboxState {
  if (count <= 0) return state.open ? { open: state.open, active: -1 } : state;
  if (state.active >= count) return { open: state.open, active: -1 };
  return state;
}

/** The id of an option, for aria-activedescendant. */
export function optionId(fieldId: string, index: number): string {
  return `${fieldId}-option-${index}`;
}

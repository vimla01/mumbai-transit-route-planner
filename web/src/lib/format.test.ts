import { describe, expect, it } from "vitest";
import { clock, duration, isNextDay, metres, stopLabel } from "./format";

/* GTFS times past 24:00:00 are the thing most likely to be got wrong here,
 * and the thing a reader is most likely to assume is a bug in the data. The
 * engine already has tests for parsing them; these are about displaying them.
 */
describe("clock", () => {
  it("renders an ordinary time unchanged", () => {
    expect(clock("09:05:00")).toBe("09:05");
  });

  it("pads a single-digit hour", () => {
    expect(clock("9:05:00")).toBe("09:05");
  });

  it("wraps past midnight and marks it", () => {
    // A train leaving 23:58 and arriving "25:40:00" arrives at 01:40 the next
    // morning. Showing 25:40 would look like a bug; showing 01:40 with no
    // marker would lose a day.
    expect(clock("25:40:00")).toBe("01:40⁺");
  });

  it("treats exactly 24:00 as the next day, not as midnight tonight", () => {
    expect(clock("24:00:00")).toBe("00:00⁺");
  });

  it("handles the late end of a service day", () => {
    expect(clock("27:15:00")).toBe("03:15⁺");
  });

  it("passes through anything it cannot read, rather than printing NaN", () => {
    expect(clock("not a time")).toBe("not a time");
    expect(clock("")).toBe("");
  });
});

describe("isNextDay", () => {
  it("is false before midnight and true from 24:00 on", () => {
    expect(isNextDay("23:59:00")).toBe(false);
    expect(isNextDay("24:00:00")).toBe(true);
    expect(isNextDay("25:40:00")).toBe(true);
  });

  it("agrees with clock about which times get the marker", () => {
    // The two are shown together, so a disagreement would put a "+" on a
    // time that is not flagged as next-day, or the reverse.
    for (const t of ["00:00:00", "09:05:00", "23:59:00", "24:00:00", "27:15:00"]) {
      expect(clock(t).endsWith("⁺")).toBe(isNextDay(t));
    }
  });
});

describe("duration", () => {
  it("shows minutes below an hour", () => {
    expect(duration(0)).toBe("0 min");
    expect(duration(60)).toBe("1 min");
    expect(duration(3540)).toBe("59 min");
  });

  it("rounds to the nearest minute rather than truncating", () => {
    expect(duration(89)).toBe("1 min");
    expect(duration(91)).toBe("2 min");
  });

  it("switches to hours at exactly one hour", () => {
    expect(duration(3600)).toBe("1 h");
  });

  it("drops the minutes part when it is zero", () => {
    expect(duration(7200)).toBe("2 h");
  });

  it("shows hours and minutes together", () => {
    expect(duration(4 * 3600 + 33 * 60)).toBe("4 h 33 min");
  });

  it("handles a walking transfer long enough to be absurd", () => {
    // 4104 s is the 5.1 km transfer that the walking budget exists to filter.
    expect(duration(4104)).toBe("1 h 8 min");
  });
});

describe("metres", () => {
  it("is empty for an absent or zero distance", () => {
    // Transfer walks come from footpaths, which carry seconds and not metres,
    // so `undefined` is a normal input and must not render "undefined".
    expect(metres(undefined)).toBe("");
    expect(metres(0)).toBe("");
  });

  it("uses metres below a kilometre", () => {
    expect(metres(134)).toBe("134 m");
    expect(metres(999)).toBe("999 m");
  });

  it("switches to kilometres at exactly 1000", () => {
    expect(metres(1000)).toBe("1.0 km");
  });

  it("keeps one decimal place in kilometres", () => {
    expect(metres(5129)).toBe("5.1 km");
  });

  it("rounds metres rather than showing a fraction of a step", () => {
    expect(metres(133.6)).toBe("134 m");
  });
});

describe("stopLabel", () => {
  it("title-cases an underscore-separated stop id", () => {
    expect(stopLabel("MAHIM_JN")).toBe("Mahim Jn");
  });

  it("handles a single word", () => {
    expect(stopLabel("DADAR")).toBe("Dadar");
  });

  it("keeps the metro prefix readable", () => {
    expect(stopLabel("METRO_VIDHAN_BHAVAN")).toBe("Metro Vidhan Bhavan");
  });

  it("does not choke on an empty id", () => {
    expect(stopLabel("")).toBe("");
  });
});

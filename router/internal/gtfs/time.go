package gtfs

import (
	"fmt"
	"strconv"
	"strings"
)

// Seconds is a time of day measured in seconds from the start of the service
// day. It is deliberately NOT a wall clock: GTFS allows hours past 23, so a
// train arriving at 01:40 on the day after it departed is 25:40:00 = 92400.
//
// WHY a named type: mixing up "seconds since service-day midnight" with a Unix
// timestamp or a duration is the kind of bug that produces plausible nonsense,
// so the compiler is made to care.
type Seconds int32

// Invalid marks an absent or unreachable time. Chosen as the maximum int32 so
// that it behaves correctly under the `<` comparisons that drive both routing
// algorithms: anything real beats it, and it never accidentally wins.
const Invalid Seconds = 1<<31 - 1

// maxHour bounds what a GTFS clock may claim.
//
// The format deliberately allows hours past 23 -- a train leaving at 23:50 and
// arriving at 01:40 the next morning is written 25:40:00 -- so 24 would be the
// wrong bound. But the hours field is otherwise unbounded, and Seconds is an
// int32, so without a ceiling an absurd value wraps SILENTLY:
//
//	ParseTime("999999:00:00") -> -694970896, no error   (a negative time of day)
//	ParseTime("596523:14:07") -> 2147483647, no error   (exactly Invalid)
//
// The second is the nastier one: it lands on the sentinel that means "never",
// so a real time becomes indistinguishable from an unreachable one. Both were
// reachable from the API's ?depart= parameter, which answered 200 and rendered
// "-193047:-28:-16" and "--:--:--" back to the caller.
//
// 48 is two whole service days, which no schedule needs -- the real Mumbai
// feed's latest call is 25:49:00. Beyond that is a broken feed or a hostile
// query, and both are better served by an error than by a negative time.
const maxHour = 48

// ParseTime reads a GTFS HH:MM:SS value, where HH may exceed 23 but not maxHour.
func ParseTime(s string) (Seconds, error) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0, fmt.Errorf("malformed GTFS time %q: want HH:MM:SS", s)
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, fmt.Errorf("malformed hour in %q: %w", s, err)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, fmt.Errorf("malformed minute in %q: %w", s, err)
	}
	sec, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, fmt.Errorf("malformed second in %q: %w", s, err)
	}
	if h < 0 || h > maxHour || m < 0 || m > 59 || sec < 0 || sec > 59 {
		return 0, fmt.Errorf("out-of-range GTFS time %q", s)
	}
	return Seconds(h*3600 + m*60 + sec), nil
}

// String renders a time back in GTFS form, keeping hours past 23.
func (s Seconds) String() string {
	if s == Invalid {
		return "--:--:--"
	}
	return fmt.Sprintf("%02d:%02d:%02d", s/3600, (s/60)%60, s%60)
}

// Day is a day of the week, Monday = 0, matching Python's date.weekday() and
// the pipeline's calendar encoding.
type Day uint8

const (
	Monday Day = iota
	Tuesday
	Wednesday
	Thursday
	Friday
	Saturday
	Sunday
)

var dayNames = [7]string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

func (d Day) String() string {
	if d > Sunday {
		return "invalid"
	}
	return dayNames[d]
}

// ParseDay accepts a weekday name, or the aliases "weekday" and "weekend".
func ParseDay(s string) (Day, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "weekday":
		// Any Monday-Friday day behaves alike in this feed; Monday stands in.
		return Monday, nil
	case "weekend", "saturday", "sat":
		return Saturday, nil
	case "sunday", "sun":
		return Sunday, nil
	}
	for i, n := range dayNames {
		if s == n || s == n[:3] {
			return Day(i), nil
		}
	}
	return 0, fmt.Errorf("unknown day %q", s)
}

// DayMask is a 7-bit set of days, bit d set when the service runs on Day d.
type DayMask uint8

func (m DayMask) Runs(d Day) bool { return m&(1<<d) != 0 }
func (m *DayMask) Set(d Day)      { *m |= 1 << d }

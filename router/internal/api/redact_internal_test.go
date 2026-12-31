package api

import "testing"

// Unit tests for the redaction rules. The end-to-end proof that the server
// actually uses them is in privacy_test.go; this file pins the rules
// themselves, including the ones nothing else would exercise.

func TestRedactQueryCoarsensCoordinates(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "a door-to-door query keeps only ~1km of precision",
			raw:  "from=19.01234,72.84567&to=18.94012,72.83567&depart=09:00",
			want: "depart=09:00&from=19.01,72.85&to=18.94,72.84",
		},
		{
			name: "stop ids are public places and survive",
			raw:  "from=ANDHERI&to=CSMT&day=weekday",
			want: "day=weekday&from=ANDHERI&to=CSMT",
		},
		{
			name: "negative coordinates keep their sign",
			raw:  "from=-19.01234,-72.84567",
			want: "from=-19.01,-72.85",
		},
		{
			name: "a parameter nobody has allowed is logged by name only",
			raw:  "from=CSMT&email=someone@example.com",
			want: "email=(redacted)&from=CSMT",
		},
		{
			name: "keys are sorted, so the same query always logs the same line",
			raw:  "to=CSMT&depart=09:00&from=ANDHERI",
			want: "depart=09:00&from=ANDHERI&to=CSMT",
		},
		{
			name: "the scalar parameters are kept, because none of them locates anyone",
			raw:  "k=4&max_walk=1200&max_transfer_walk=2000",
			want: "k=4&max_transfer_walk=2000&max_walk=1200",
		},
		{
			name: "an empty query stays empty rather than becoming noise",
			raw:  "",
			want: "",
		},
		{
			name: "a query that will not parse is dropped whole",
			raw:  "from=%zz",
			want: "(unparseable)",
		},
		{
			name: "whitespace around a coordinate does not defeat the match",
			raw:  "from=19.01234 , 72.84567",
			want: "from=19.01,72.85",
		},
		{
			// The hole the end-to-end test found: one stray keystroke makes
			// the value unparseable, and the first version of this treated
			// unparseable as "must be a stop id" and logged it whole.
			name: "a coordinate with a typo is still a coordinate",
			raw:  "from=19.01234,72.84567x",
			want: "from=19.01,72.85x",
		},
		{
			// Half a position is still more than a log needs, and there is no
			// pair here to coarsen, so the value goes entirely.
			name: "a lone precise number is dropped rather than guessed at",
			raw:  "from=19.01234",
			want: "from=(redacted)",
		},
		{
			// A stop id has no decimals, so none of the above fires.
			name: "an underscored stop id passes through untouched",
			raw:  "to=METRO_WESTERN_EXP_HIGHWAY",
			want: "to=METRO_WESTERN_EXP_HIGHWAY",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := redactQuery(c.raw); got != c.want {
				t.Errorf("redactQuery(%q)\n got %q\nwant %q", c.raw, got, c.want)
			}
		})
	}
}

func TestRedactQueryBoundsOneValue(t *testing.T) {
	long := "from=" + string(make([]byte, 0)) + stringOfLength(200)
	got := redactQuery(long)
	// An unbounded value from the caller is a way to flood the log. The
	// trailing marker says the value was cut rather than being that short.
	if len(got) > maxLoggedValue+16 {
		t.Errorf("a 200-character value logged %d characters: %q", len(got), got)
	}
	if !hasSuffix(got, "...") {
		t.Errorf("a clamped value should say it was clamped, got %q", got)
	}
}

func TestCoarsenCoordsRewritesInsideAMessage(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{
			// The default-level WARN line that started all this.
			in:   "origin 72.84567,19.01234 is more than 500 m from any walkable street",
			want: "origin 72.85,19.01 is more than 500 m from any walkable street",
		},
		{
			in:   `"19.01234,72.84567x" is not lat,lng`,
			want: `"19.01,72.85x" is not lat,lng`,
		},
		{
			// Nothing coordinate-shaped: untouched, so ordinary messages stay
			// readable and useful.
			in:   "day must be a weekday name, or weekday/weekend",
			want: "day must be a weekday name, or weekday/weekend",
		},
		{
			// "lat,lng" is prose in several messages and must not be mangled.
			in:   "from is required, as lat,lng or a stop id",
			want: "from is required, as lat,lng or a stop id",
		},
		{
			// Whole numbers are not coordinate-shaped here, and a bare pair of
			// integers is far likelier to be something else.
			in:   "k must be a whole number from 1 to 8",
			want: "k must be a whole number from 1 to 8",
		},
	}
	for _, c := range cases {
		if got := coarsenCoords(c.in); got != c.want {
			t.Errorf("coarsenCoords(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func stringOfLength(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'x'
	}
	return string(b)
}

func hasSuffix(s, suf string) bool {
	return len(s) >= len(suf) && s[len(s)-len(suf):] == suf
}

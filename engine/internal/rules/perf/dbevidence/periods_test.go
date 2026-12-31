package dbevidence

import "testing"

func TestPeriodsReadNaturally(t *testing.T) {
	halfDay, dayAndAHalf := 0.2, 1.5
	for _, test := range []struct {
		days        *float64
		event, want string
	}{
		{nil, "statistics were reset", "since statistics were reset"},
		{&halfDay, "statistics were reset", "since statistics were reset less than a day ago"},
		{&dayAndAHalf, "the server started", "in the 1 day since the server started"},
	} {
		if got := sinceEvent(test.days, test.event); got != test.want {
			t.Errorf("got %q, want %q", got, test.want)
		}
	}
}

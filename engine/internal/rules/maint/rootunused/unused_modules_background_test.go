package rootunused

import "testing"

func TestInBackgroundReturnsTheResult(t *testing.T) {
	if result := inBackground(func() int { return 7 })(); result != 7 {
		t.Fatalf("result %d", result)
	}
}

func TestInBackgroundPassesAPanicToTheWaiter(t *testing.T) {
	wait := inBackground(func() int { panic("match failure") })
	defer func() {
		if recovered := recover(); recovered != "match failure" {
			t.Fatalf("recovered %v", recovered)
		}
	}()
	wait()
}

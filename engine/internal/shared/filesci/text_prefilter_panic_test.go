package filesci

import "testing"

type brokenTexts struct{}

func (brokenTexts) RawText(string, *[]byte, int64) ([]byte, bool) { panic("broken read") }

func TestAPanicOfAPrefilterReaderReachesTheCaller(t *testing.T) {
	defer func() {
		if failure := recover(); failure != "broken read" {
			t.Errorf("the caller saw %v", failure)
		}
	}()
	(&textPrefilter{}).candidates(brokenTexts{}, []string{"a", "b", "c"})
}

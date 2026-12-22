package lwconfig

import "testing"

func TestOptionsOfTheRemovedEngineSayToDropThem(t *testing.T) {
	for _, testCase := range []struct {
		args []string
		want string
	}{
		{[]string{"--engine", "js"}, "--engine js"},
		{[]string{"--engine=native", "."}, "--engine native"},
		{[]string{"--native"}, "--native"},
		{[]string{"--engine", "go"}, ""},
		{[]string{"--", "--native"}, ""},
	} {
		err := removedEngineOption(testCase.args)
		if testCase.want == "" {
			if err != nil {
				t.Errorf("%v: %v", testCase.args, err)
			}
			continue
		}
		want := "The TypeScript engine was removed in Loadwise 0.13; remove " + testCase.want + " from the command.\n"
		if failure, ok := err.(*Error); !ok || failure.Stderr() != want {
			t.Errorf("%v: %v", testCase.args, err)
		}
	}
}

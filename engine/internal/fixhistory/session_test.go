package fixhistory

import "testing"

func TestIsAgentSession(t *testing.T) {
	for _, test := range []struct {
		environment map[string]string
		want        bool
	}{
		{map[string]string{}, false},
		{map[string]string{"CI": "true"}, false},
		{map[string]string{"LOADWISE_AGENT": "1"}, true},
		{map[string]string{"LOADWISE_AGENT": "0", "CLAUDECODE": "1"}, false},
		{map[string]string{"AI_AGENT": " tool "}, true},
		{map[string]string{"AI_AGENT": "Off"}, false},
		{map[string]string{"CODEX_TOOL_CALL_ID": "1"}, false},
		{map[string]string{"CODEX_TOOL_CALL_ID": "1", "CODEX_THREAD_ID": "2"}, true},
		{map[string]string{"GEMINI_CLI": "1"}, true},
		{map[string]string{"GEMINI_CLI": "true"}, false},
	} {
		lookup := func(name string) (string, bool) { value, set := test.environment[name]; return value, set }
		if got := agentSession(lookup); got != test.want {
			t.Errorf("%v: %v", test.environment, got)
		}
	}
}

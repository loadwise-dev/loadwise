package fixhistory

import (
	"os"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

var (
	// Use markers supplied to agent commands. IDE names, credentials and CI also occur in ordinary terminals.
	sessionMarkers = []string{
		"CLAUDE_CODE_CHILD_SESSION", "CLAUDECODE", "CURSOR_AGENT", "WINDSURF_AGENT", "CLINE_ACTIVE", "ROO_CODE",
		"AIDER", "GEMINI_CLI", "COPILOT_AGENT",
	}
	disabledValues = []string{"0", "false", "no", "off", "none", "disabled"}
)

// IsAgentSession is lib/shared/agent/agent-session.ts: whether an AI agent runs this process.
func IsAgentSession() bool { return agentSession(os.LookupEnv) }

func agentSession(lookup func(string) (string, bool)) bool {
	if chosen, set := lookup("LOADWISE_AGENT"); set {
		return chosen == "1"
	}
	value := func(name string) string {
		text, _ := lookup(name)
		return text
	}
	if agent := jskit.Trim(value("AI_AGENT")); agent != "" && !slices.ContainsFunc(disabledValues,
		func(disabled string) bool { return strings.EqualFold(agent, disabled) }) {
		return true
	}
	if jskit.Trim(value("CODEX_TOOL_CALL_ID")) != "" && jskit.Trim(value("CODEX_THREAD_ID")) != "" {
		return true
	}
	return slices.ContainsFunc(sessionMarkers, func(name string) bool { return value(name) == "1" })
}

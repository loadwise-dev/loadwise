package editorsetup

import (
	"github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/replay"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// The inherited names of lib/shared/system/child-environment.ts: an editor or npm child gets nothing else.
var inheritedNames = strings.Fields(`
	PATH PATHEXT PWD HOME USER LOGNAME SHELL TMPDIR TMP TEMP
	SystemRoot SYSTEMROOT windir WINDIR SystemDrive SYSTEMDRIVE COMSPEC ComSpec
	USERPROFILE USERNAME HOMEDRIVE HOMEPATH APPDATA LOCALAPPDATA PROGRAMDATA
	ProgramFiles ProgramFiles(x86) ProgramW6432 PROCESSOR_ARCHITECTURE NUMBER_OF_PROCESSORS
	LANG LANGUAGE LC_ALL LC_CTYPE LC_MESSAGES LC_NUMERIC LC_TIME TZ TERM COLORTERM
	NO_COLOR FORCE_COLOR COLUMNS LINES CI GITHUB_ACTIONS GITHUB_EVENT_NAME GITHUB_EVENT_PATH GITHUB_WORKSPACE
	XDG_CACHE_HOME XDG_CONFIG_HOME XDG_DATA_HOME XDG_STATE_HOME XDG_RUNTIME_DIR
	FLATPAK_XDG_CONFIG_HOME FLATPAK_XDG_DATA_HOME DISPLAY WAYLAND_DISPLAY XAUTHORITY DBUS_SESSION_BUS_ADDRESS
	TERM_PROGRAM TERMINAL_EMULATOR NVIM VIM_TERMINAL INSIDE_EMACS __CFBundleIdentifier
	VSCODE_GIT_ASKPASS_NODE VSCODE_GIT_ASKPASS_MAIN
	BROWSER DESKTOP_SESSION KDE_FULL_SESSION KDE_SESSION_VERSION
	XDG_CONFIG_DIRS XDG_CURRENT_DESKTOP XDG_DATA_DIRS XDG_SESSION_TYPE
	NODE_ENV NODE_OPTIONS NODE_PATH NODE_EXTRA_CA_CERTS NODE_NO_WARNINGS NODE_COMPILE_CACHE NODE_DISABLE_COMPILE_CACHE
	NODE_V8_COVERAGE NODE_USE_SYSTEM_CA SSL_CERT_FILE SSL_CERT_DIR
	npm_execpath npm_config_cache npm_config_registry npm_config_userconfig npm_config_cafile npm_config_offline
	BUN_CONFIG_REGISTRY NPM_CONFIG_CACHE NPM_CONFIG_REGISTRY NPM_CONFIG_USERCONFIG NPM_CONFIG_CAFILE NPM_CONFIG_OFFLINE
	GOGC GOMEMLIMIT GOMAXPROCS GOTRACEBACK RAYON_NUM_THREADS BIOME_BINARY
	GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES
	GIT_CEILING_DIRECTORIES GIT_CONFIG_GLOBAL GIT_CONFIG_SYSTEM GIT_CONFIG_NOSYSTEM GIT_ATTR_NOSYSTEM
	GIT_IMPLICIT_WORK_TREE GIT_SHALLOW_FILE GIT_NO_REPLACE_OBJECTS GIT_REPLACE_REF_BASE GIT_GRAFT_FILE
	GIT_TERMINAL_PROMPT GIT_OPTIONAL_LOCKS GIT_LITERAL_PATHSPECS GIT_NOGLOB_PATHSPECS GIT_GLOB_PATHSPECS
	GIT_ICASE_PATHSPECS GIT_PREFIX GIT_DISCOVERY_ACROSS_FILESYSTEM
	AI_AGENT AIDER ROO_CODE CLAUDECODE CLAUDE_CODE_CHILD_SESSION CLAUDE_PROJECT_DIR CLINE_ACTIVE CODEX_THREAD_ID CODEX_TOOL_CALL_ID
	COPILOT_AGENT CURSOR_AGENT GEMINI_CLI WINDSURF_AGENT
	LOADWISE_AGENT LOADWISE_ALLOW_BIOME LOADWISE_AST_GREP_DIR LOADWISE_BATCH_SOURCE_BYTES
	LOADWISE_CHECK_DEBUG LOADWISE_CHECK_TIMINGS LOADWISE_CHECKER_GROUP LOADWISE_CHECKER_TIMEOUT_MS
	LOADWISE_CONCURRENCY LOADWISE_CONFIG LOADWISE_CPU_PROBE_ENGINE LOADWISE_CPU_PROBE_RECORD
	LOADWISE_CRASH_REPORTS
	LOADWISE_EXIT_NOTICE LOADWISE_WATCH_STOP
	LOADWISE_EDITOR_SCAN LOADWISE_EDITOR_SHARED_MARKUP LOADWISE_EDITOR_WATCH_EVENTS
	LOADWISE_ENGINE_BINARY LOADWISE_ENGINE_RULES LOADWISE_ENGINE_UNITS LOADWISE_FINISH_GOLDEN
	LOADWISE_FIX_SCAN LOADWISE_HEAP_RESPAWNED LOADWISE_INTERNAL_COLLECT_FIX_SIGNALS
	LOADWISE_INTERNAL_ENGINE_SESSION LOADWISE_INTERNAL_RUN_HIDDEN_RULES LOADWISE_INTERNAL_WATCH_SCAN
	LOADWISE_LAUNCHER_REQUEST LOADWISE_MAINT_WORKERS LOADWISE_NO_CACHE LOADWISE_ONLINE
	LOADWISE_OSV_CACHE_TTL_SECONDS LOADWISE_OSV_URL LOADWISE_PACKAGE_ROOT LOADWISE_PGO_PROFILE_DIR LOADWISE_PROGRAM_CHECKERS
	LOADWISE_REPLAY LOADWISE_SCAN_CACHE_MAX_ENTRIES LOADWISE_SCAN_CACHE_ROOT LOADWISE_SHOW_UNPROVEN_RULES
	LOADWISE_SKIP_EDITOR_REFRESH LOADWISE_STRICT_COVERAGE LOADWISE_TAINT_CALL_HOPS LOADWISE_TUI_SAFE_ONLY
	LOADWISE_NODE_PATH LOADWISE_NODE_VERSION
	LOADWISE_MODULE_TRACE LOADWISE_NETWORK_GUARD_LOG LOADWISE_TEST_RESPAWN_LOG LOADWISE_TEST_KEEP
	EDITOR_TEST_LOG EDITOR_TEST_EXTENSIONS EDITOR_TEST_LIST_STATUS EDITOR_TEST_UNINSTALL_STATUS`)

// In a remote, WSL or Codespaces terminal `code` is a small client that reaches the open window through these. The last
// three move the folders a desktop editor keeps its extensions and settings in.
var editorCliVariables = []string{"VSCODE_IPC_HOOK_CLI", "VSCODE_CLIENT_COMMAND", "VSCODE_CLIENT_COMMAND_CWD",
	"WSL_DISTRO_NAME", "WSL_INTEROP", "VSCODE_PORTABLE", "VSCODE_EXTENSIONS", "VSCODE_APPDATA"}

var (
	networkName  = lazyregexp.MustCompile(`(?i)^(?:(?:https?|all|no)_proxy|node_use_env_proxy|npm_config_(?:proxy|https?_proxy|noproxy|strict_ssl))$`)
	gitConfigKey = lazyregexp.MustCompile(`^GIT_CONFIG_KEY_(\d+)$`)
)

var gitSettings = []string{"core.hookspath", "core.worktree", "core.ignorecase", "core.excludesfile",
	"core.attributesfile", "core.autocrlf", "core.eol", "safe.directory"}

func isInherited(name string) bool {
	if runtime.GOOS == "windows" {
		return slices.ContainsFunc(inheritedNames, func(known string) bool { return strings.EqualFold(known, name) })
	}
	return slices.Contains(inheritedNames, name)
}

// childEnvironment is childEnvironment of child-environment.ts.
func childEnvironment() []string {
	environment := []string{}
	indexes := []int{}
	for _, entry := range os.Environ() {
		name, value, found := strings.Cut(entry, "=")
		if !found || name == "" {
			continue
		}
		if isInherited(name) {
			// Nested checks cannot see the build-server markers filtered out
			// here. Never pass an opt-in the parent would have ignored.
			if value == "1" && strings.EqualFold(name, "LOADWISE_REPLAY") && !replay.Enabled() {
				continue
			}
			environment = append(environment, entry)
		}
		if runtime.GOOS == "windows" {
			name = strings.ToUpper(name)
		}
		if match := gitConfigKey.FindStringSubmatch(name); match != nil {
			if index, err := strconv.Atoi(match[1]); err == nil {
				indexes = append(indexes, index)
			}
		}
	}
	return append(environment, gitEnvironment(indexes)...)
}

// gitEnvironment forwards the listed Git settings of the indexed configuration, never the whole list: unrelated entries
// can carry HTTP authorization headers.
func gitEnvironment(indexes []int) []string {
	count, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GIT_CONFIG_COUNT")))
	if err != nil || count <= 0 {
		return nil
	}
	slices.Sort(indexes)
	environment := []string{}
	copied := 0
	for _, index := range indexes {
		suffix := strconv.Itoa(index)
		key := os.Getenv("GIT_CONFIG_KEY_" + suffix)
		if index >= count || !slices.Contains(gitSettings, strings.ToLower(key)) {
			continue
		}
		position := strconv.Itoa(copied)
		environment = append(environment, "GIT_CONFIG_KEY_"+position+"="+key,
			"GIT_CONFIG_VALUE_"+position+"="+os.Getenv("GIT_CONFIG_VALUE_"+suffix))
		copied++
	}
	if copied > 0 {
		environment = append(environment, "GIT_CONFIG_COUNT="+strconv.Itoa(copied))
	}
	return environment
}

// networkEnvironment is childEnvironment with the user's proxy settings, for a child that uses the network.
func networkEnvironment() []string {
	environment := childEnvironment()
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); networkName.MatchString(name) {
			environment = append(environment, entry)
		}
	}
	return environment
}

// editorEnvironment is for editor CLI commands only; none opens a window, so none needs a connection string.
func editorEnvironment() []string {
	environment := childEnvironment()
	for _, name := range editorCliVariables {
		if value, set := os.LookupEnv(name); set {
			environment = append(environment, name+"="+value)
		}
	}
	if runtime.GOOS != "windows" {
		return environment
	}
	environment = slices.DeleteFunc(environment, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, "VSCODE_DEV") || strings.EqualFold(name, "ELECTRON_RUN_AS_NODE")
	})
	return append(environment, "ELECTRON_RUN_AS_NODE=1")
}

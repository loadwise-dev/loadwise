// Select names before reading values. Only perf db may read connection settings.
// Keep CLI, watch, editor, hook and worker launches on the same inheritance policy.
const inheritedNames = new Set(
  `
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
    EDITOR_TEST_LOG EDITOR_TEST_EXTENSIONS EDITOR_TEST_LIST_STATUS EDITOR_TEST_UNINSTALL_STATUS
  `
    .trim()
    .split(/\s+/),
);

const windowsNames = new Set([...inheritedNames].map((name) => name.toUpperCase()));

function isInherited(name: string): boolean {
  return process.platform === 'win32' ? windowsNames.has(name.toUpperCase()) : inheritedNames.has(name);
}

// Git hooks can select a temporary worktree configuration. Never forward the whole
// indexed list because unrelated entries can carry HTTP authorization headers.
const gitSettings = new Set([
  'core.hookspath',
  'core.worktree',
  'core.ignorecase',
  'core.excludesfile',
  'core.attributesfile',
  'core.autocrlf',
  'core.eol',
  'safe.directory',
]);

function copyGitSettings(environment: NodeJS.ProcessEnv, names: string[]): void {
  const count = Number(process.env.GIT_CONFIG_COUNT);
  if (!Number.isSafeInteger(count) || count <= 0) return;
  const indexes = names
    .map((name) => /^GIT_CONFIG_KEY_(\d+)$/.exec(process.platform === 'win32' ? name.toUpperCase() : name)?.[1])
    .filter((index) => index !== undefined && Number(index) < count)
    .sort((left, right) => Number(left) - Number(right));
  let copied = 0;
  for (const index of indexes) {
    const key = process.env[`GIT_CONFIG_KEY_${index}`];
    if (!key || !gitSettings.has(key.toLowerCase())) continue;
    environment[`GIT_CONFIG_KEY_${copied}`] = key;
    environment[`GIT_CONFIG_VALUE_${copied}`] = process.env[`GIT_CONFIG_VALUE_${index}`];
    copied++;
  }
  if (copied) environment.GIT_CONFIG_COUNT = String(copied);
}

// npm and Node read a proxy from these. A proxy URL can hold a password, so only launches that use the network get them.
const networkName =
  /^(?:(?:https?|all|no)_proxy|node_use_env_proxy|npm_config_(?:proxy|https?_proxy|noproxy|strict_ssl))$/i;

/** childEnvironment with the user's proxy settings, for a child that uses the network. */
export function networkEnvironment(overrides?: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  const environment = childEnvironment(overrides);
  for (const name of Object.keys(process.env)) {
    if (networkName.test(name)) environment[name] = process.env[name];
  }
  return environment;
}

// The Go engine disables replay on these build servers even if CI is unset.
// Preserve that decision across nested launches without passing vendor values.
const buildServerNames = new Set(['TF_BUILD', 'JENKINS_URL', 'TEAMCITY_VERSION', 'CODEBUILD_BUILD_ID']);

function omitBuildServerReplay(environment: NodeJS.ProcessEnv): void {
  const canonical = (name: string) => (process.platform === 'win32' ? name.toUpperCase() : name);
  const enabled = Object.keys(environment).filter(
    (name) => canonical(name) === 'LOADWISE_REPLAY' && environment[name] === '1',
  );
  if (!enabled.length) return;
  if (Object.keys(process.env).some((name) => buildServerNames.has(canonical(name)) && process.env[name])) {
    for (const name of enabled) delete environment[name];
  }
}

/** For the scan engine with `args`, which looks dependencies up itself under --online. */
export function engineEnvironment(args: readonly string[], overrides: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  const endOfOptions = args.indexOf('--');
  const options = endOfOptions === -1 ? args : args.slice(0, endOfOptions);
  const online = options.includes('--online');
  const environment = online ? networkEnvironment(overrides) : childEnvironment(overrides);
  omitBuildServerReplay(environment);
  // The option asks the same of this process as the variable does; the engine reads the variable.
  if (online && process.execArgv.includes('--use-env-proxy')) environment.NODE_USE_ENV_PROXY = '1';
  return environment;
}

/** For another process of this CLI with `args`, which sends its own crash reports to the user's destination. */
export function cliEnvironment(args: readonly string[], overrides: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  const environment = engineEnvironment(args, overrides);
  const destination = process.env.LOADWISE_SENTRY_DSN;
  if (destination !== undefined) environment.LOADWISE_SENTRY_DSN = destination;
  return environment;
}

/** Filter inherited names and command overrides before reading their values. */
export function childEnvironment(overrides?: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  const environment: NodeJS.ProcessEnv = {};
  const names = Object.keys(process.env);
  for (const name of names) {
    if (isInherited(name)) environment[name] = process.env[name];
  }
  copyGitSettings(environment, names);
  if (overrides) {
    for (const name of Object.keys(overrides)) {
      if (isInherited(name)) environment[name] = overrides[name];
    }
  }
  return environment;
}

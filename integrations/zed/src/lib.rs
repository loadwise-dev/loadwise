use zed_extension_api::{self as zed, settings::LspSettings};

const SERVER_ID: &str = "loadwise";
const PROJECT_MANIFEST: &str = "package.json";
const DEPENDENCY_FIELDS: [&str; 3] = ["dependencies", "devDependencies", "optionalDependencies"];
const LOCAL_PACKAGE: &str = "node_modules/loadwise";
const REGISTERED_SERVER_FILE: &str = "server.json";
// Zed cannot see whether an unindexed `node_modules` holds the CLI, so Node checks at launch and
// falls back to the installed server when the declared dependency is not installed.
const LOCAL_OR_INSTALLED_LAUNCHER: &str = r#"
const fs = require('node:fs');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { pathToFileURL } = require('node:url');
const [localPackage, hint, count, ...rest] = process.argv.slice(1);
const serverArgs = rest.slice(0, Number(count));
const [command, ...args] = rest.slice(Number(count));
function runCli(file, options) {
    process.argv = [process.execPath, file, ...options];
    return import(pathToFileURL(file).href);
}
function failed(message) {
    console.error(message);
    process.exitCode = 1;
}
function spawnFailed(error) {
    if (error.code === 'ENOENT') return failed(hint);
    failed('Could not start Loadwise with ' + command + ': ' + error.message);
}
function parseSemver(version) {
    if (typeof version !== 'string' || version.length > 256) return;
    const semver = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9a-z-]+(?:\.[0-9a-z-]+)*))?(?:\+[0-9a-z-]+(?:\.[0-9a-z-]+)*)?$/i;
    const parsed = semver.exec(version);
    if (!parsed || parsed[4]?.split('.').some(id => /^0\d+$/.test(id))) return;
    return { major: Number(parsed[1]), minor: Number(parsed[2]), patch: Number(parsed[3]), prerelease: parsed[4] };
}
function versionCompatible(version, referenceVersion) {
    const parsed = parseSemver(version);
    if (!parsed) return false;
    if (parsed.major === 0 && parsed.minor < 6) return false;
    if (referenceVersion !== undefined) {
        if (version === referenceVersion || version === '0.9.0-rc.1') return true;
        const ref = parseSemver(referenceVersion);
        if (ref && (parsed.major > ref.major || (parsed.major === ref.major && parsed.minor > ref.minor))) return false;
        return !parsed.prerelease;
    }
    return !parsed.prerelease || version === '0.9.0-rc.1';
}
function registeredVersion() {
    if (!args.length || typeof args[0] !== 'string' || !path.isAbsolute(args[0])) return;
    for (let dir = path.dirname(args[0]); ; dir = path.dirname(dir)) {
        try {
            const manifest = JSON.parse(fs.readFileSync(path.join(dir, 'package.json'), 'utf8'));
            if (manifest?.name === 'loadwise' && typeof manifest.version === 'string') return manifest.version;
        } catch {
            // Keep walking up to the package root.
        }
        if (path.dirname(dir) === dir) return;
    }
}
function executable(file) {
    try {
        if (!fs.statSync(file).isFile()) return false;
        fs.accessSync(file, fs.constants.X_OK);
        return true;
    } catch {
        return false;
    }
}
function missingEngine(packageRoot, manifest) {
    if (process.env.LOADWISE_ENGINE_BINARY !== undefined) return false;
    const pins = manifest.loadwiseEngine?.sha256 ?? {};
    if (!manifest.scripts?.['build:engine'] && !Object.keys(pins).length) return false;
    const file = process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine';
    if (executable(path.join(packageRoot, 'engine', 'bin', file))) return false;
    const target = `${process.platform}-${process.arch}`;
    if (!pins[target]) return true;
    const name = '@loadwise/engine-' + target;
    try {
        const installed = require('node:module').createRequire(path.join(packageRoot, 'package.json')).resolve(name + '/package.json');
        const engine = JSON.parse(fs.readFileSync(installed, 'utf8'));
        if (engine.name !== name || engine.version !== manifest.version) return true;
        return !executable(path.join(path.dirname(installed), 'bin', file));
    } catch {
        return true;
    }
}
function compareSemver(a, b) {
    if (a.major !== b.major) return a.major - b.major;
    if (a.minor !== b.minor) return a.minor - b.minor;
    if (a.patch !== b.patch) return a.patch - b.patch;
    if (!a.prerelease && !b.prerelease) return 0;
    if (!a.prerelease) return 1;
    if (!b.prerelease) return -1;
    const left = a.prerelease.split('.');
    const right = b.prerelease.split('.');
    for (let i = 0; i < Math.max(left.length, right.length); i++) {
        if (left[i] === undefined) return -1;
        if (right[i] === undefined) return 1;
        const leftNum = /^\d+$/.test(left[i]);
        const rightNum = /^\d+$/.test(right[i]);
        if (leftNum && rightNum) {
            const diff = Number(left[i]) - Number(right[i]);
            if (diff !== 0) return diff;
        } else if (leftNum !== rightNum) {
            return leftNum ? -1 : 1;
        } else if (left[i] !== right[i]) {
            return left[i] < right[i] ? -1 : 1;
        }
    }
    return 0;
}
// The bounds of one comparator, in npm's range syntax. A partial version such as 22 or 22.x stands for all it covers.
function comparatorBounds(token) {
    const match = /^(>=|<=|>|<|=|\^|~>?)?v?([x*]|\d+)(?:\.([x*]|\d+))?(?:\.([x*]|\d+))?(?:-([0-9a-z.-]+))?(?:\+[0-9a-z.-]+)?$/i.exec(token);
    if (!match) return;
    const [, op = '=', ...parts] = match;
    const [major, minor, patch] = parts.slice(0, 3).map(part => /^\d+$/.test(part ?? '') ? Number(part) : undefined);
    if (major === undefined) return op === '<' || op === '>' ? undefined : [];
    const at = (nextMajor, nextMinor = 0, nextPatch = 0) => ({ major: nextMajor, minor: nextMinor, patch: nextPatch });
    const partial = minor === undefined || patch === undefined;
    const floor = partial ? at(major, minor) : { ...at(major, minor, patch), prerelease: parts[3] };
    const after = minor === undefined ? at(major + 1) : at(major, minor + 1);
    const from = version => compareSemver(version, floor) >= 0;
    const below = end => version => compareSemver(version, end) < 0;
    const tests = {
        '>=': [from],
        '<': [below(floor)],
        '>': [version => partial ? compareSemver(version, after) >= 0 : compareSemver(version, floor) > 0],
        '<=': [version => partial ? compareSemver(version, after) < 0 : compareSemver(version, floor) <= 0],
        '=': partial ? [from, below(after)] : [version => compareSemver(version, floor) === 0],
        '^': [from, below(major || minor === undefined ? at(major + 1) : minor || patch === undefined ? at(0, minor + 1) : at(0, 0, patch + 1))],
    };
    const accepts = tests[op] ?? [from, below(after)];
    return [{ floor, accepts: version => accepts.every(test => test(version)) }];
}
// Installed loadwise packages carry no semver dependency, so the launcher reads `engines.node` itself.
function satisfiesNodeRange(version, range) {
    const actual = parseSemver(version);
    if (!actual || typeof range !== 'string') return false;
    return range.split('||').some(clause => {
        const tokens = clause
            .replace(/^\s*(\S+)\s+-\s+(\S+)\s*$/, '>=$1 <=$2')
            .replace(/([<>=^~])\s+/g, '$1')
            .split(/\s+/)
            .filter(Boolean);
        const comparators = tokens.map(comparatorBounds);
        if (comparators.includes(undefined)) return false;
        const bounds = comparators.flat();
        // npm accepts a prerelease only where the range names one of the same version.
        const named = ({ floor }) => floor.prerelease && ['major', 'minor', 'patch'].every(part => floor[part] === actual[part]);
        return bounds.every(({ accepts }) => accepts(actual)) && (!actual.prerelease || bounds.some(named));
    });
}
function packageCli(directory, referenceVersion) {
    if (!directory) return;
    try {
        const root = fs.realpathSync.native(directory);
        const manifestFile = path.join(root, 'package.json');
        if (!fs.lstatSync(manifestFile).isFile()) return;
        const manifest = JSON.parse(fs.readFileSync(manifestFile, 'utf8'));
        const { name, version, bin, engines } = manifest;
        if (name !== 'loadwise' || !versionCompatible(version, referenceVersion)) return;
        if (engines?.node !== undefined) {
            if (!satisfiesNodeRange(process.versions.node, engines.node)) return;
        }
        if (typeof bin?.loadwise !== 'string' || path.isAbsolute(bin.loadwise)) return;
        const script = fs.realpathSync.native(path.resolve(root, bin.loadwise));
        const relative = path.relative(root, script);
        if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) return;
        if (!fs.statSync(script).isFile()) return;
        if (missingEngine(root, manifest)) return;
        return script;
    } catch {
        // Missing files and invalid manifests fall back to the installed server.
    }
}
function installedCli(command) {
    // Resolve package layouts without evaluating a shell shim or its arguments.
    const folder = path.dirname(command);
    const roots = path.basename(folder) === '.bin'
        ? [path.dirname(folder)]
        : [path.join(folder, 'node_modules'), path.join(folder, 'global/5/node_modules')];
    // A broken pin must not silently select another package manager's global CLI.
    function addGlobal(home, prefix) {
        if (!home || !path.isAbsolute(home) || path.relative(path.join(home, 'bin'), folder) !== '') return;
        roots.push(path.join(home, prefix, 'node_modules'));
    }
    const { LOCALAPPDATA, USERPROFILE, BUN_INSTALL, PNPM_HOME } = process.env;
    addGlobal(LOCALAPPDATA && path.join(LOCALAPPDATA, 'Yarn'), 'Data/global');
    addGlobal(BUN_INSTALL || (USERPROFILE && path.join(USERPROFILE, '.bun')), 'install/global');
    addGlobal(PNPM_HOME, 'global/5');
    for (const root of roots) {
        const entry = packageCli(path.join(root, 'loadwise'));
        if (entry) return entry;
    }
}
async function launch() {
    const cli = packageCli(localPackage, registeredVersion());
    if (cli) {
        try {
            return await runCli(cli, serverArgs);
        } catch (error) {
            // Only the initial import can fall back. The CLI owns later asynchronous startup.
            const missingModule = error?.code === 'ERR_MODULE_NOT_FOUND' || error?.code === 'MODULE_NOT_FOUND';
            if (!missingModule || process.stdin.readableFlowing !== null || process.stdout.bytesWritten) throw error;
            console.error('Incomplete local Loadwise installation: ' + error.message);
        }
    }
    if (!command) return failed(hint);
    if (process.platform === 'win32' && /^loadwise\.(cmd|ps1)$/i.test(path.basename(command))) {
        const installed = installedCli(command);
        return installed ? runCli(installed, args) : failed(hint);
    }
    try {
        const child = spawn(command, args, { stdio: 'inherit', windowsHide: true })
            .on('error', spawnFailed)
            .on('exit', (code, signal) => {
                const number = require('node:os').constants.signals[signal];
                process.exit(code ?? (number ? 128 + number : 1));
            });
        for (const signal of ['SIGTERM', 'SIGINT']) process.on(signal, () => child.kill(signal));
    } catch (error) {
        spawnFailed(error);
    }
}
launch().catch(error => failed(error?.message ?? String(error)));
"#;
const SETUP_HINT: &str = "Loadwise language server not found. Run `npx loadwise editor setup --editor zed` or set lsp.loadwise.binary.path in Zed settings.";

struct Loadwise;

fn default_server_args() -> Vec<String> {
    vec!["lsp".to_owned(), "--stdio".to_owned()]
}

/// Zed only reads files it has indexed and leaves ignored folders such as `node_modules` unindexed,
/// so the root manifest's dependency declares the project-local install.
fn declares_loadwise(worktree: &zed::Worktree) -> bool {
    let Some(manifest) = worktree
        .read_text_file(PROJECT_MANIFEST)
        .ok()
        .and_then(|content| zed::serde_json::from_str::<zed::serde_json::Value>(&content).ok())
    else {
        return false;
    };
    DEPENDENCY_FIELDS.iter().any(|field| {
        manifest
            .get(field)
            .and_then(|dependencies| dependencies.get(SERVER_ID))
            .is_some()
    })
}

fn windows_shim(command: &str) -> bool {
    let filename = command.rsplit(['/', '\\']).next().unwrap_or_default();
    filename.eq_ignore_ascii_case("loadwise.cmd") || filename.eq_ignore_ascii_case("loadwise.ps1")
}

/// Runs the project's own Loadwise CLI through Node so the same launch works on every
/// platform, including Windows where `node_modules/.bin/loadwise` is a shell shim. The launch
/// falls back to an installed server when the local CLI is missing, for example before
/// `npm install`, and otherwise prints the setup hint instead of Node's "Cannot find module".
fn server_command(
    worktree: &zed::Worktree,
    server_args: Vec<String>,
    installed: Option<(String, Vec<String>)>,
    allow_local: bool,
) -> Option<(String, Vec<String>)> {
    let local = allow_local && declares_loadwise(worktree);
    let shim = installed
        .as_ref()
        .is_some_and(|(command, _)| windows_shim(command));
    if !local && !shim {
        return installed;
    }
    let Some(node) = worktree
        .which("node")
        .or_else(|| zed::node_binary_path().ok())
    else {
        return installed.filter(|_| !shim);
    };
    let package = if local {
        format!(
            "{}/{}",
            worktree.root_path().trim_end_matches(['/', '\\']),
            LOCAL_PACKAGE
        )
    } else {
        String::new()
    };
    let mut args = vec![
        "-e".to_owned(),
        LOCAL_OR_INSTALLED_LAUNCHER.to_owned(),
        package,
        SETUP_HINT.to_owned(),
        server_args.len().to_string(),
    ];
    args.extend(server_args);
    if let Some((command, fallback_args)) = installed {
        args.push(command);
        args.extend(fallback_args);
    }
    Some((node, args))
}

/// Parse the user-level server recorded by `loadwise editor setup --editor zed`.
fn registered_command(
    content: &str,
    overrides: Option<&[String]>,
) -> Option<(String, Vec<String>)> {
    let server: zed::serde_json::Value = zed::serde_json::from_str(content).ok()?;
    let command = server.get("command")?.as_str()?.to_owned();
    if command.trim().is_empty() {
        return None;
    }
    let mut args = server
        .get("args")?
        .as_array()?
        .iter()
        .map(|argument| argument.as_str().map(str::to_owned))
        .collect::<Option<Vec<_>>>()?;
    // Setup pins Node and a script followed by the default arguments. A truncated
    // registration could otherwise start plain Node on the language server's stdin.
    let defaults = default_server_args();
    if args.len() != defaults.len() + 1 || args[0].trim().is_empty() || !args.ends_with(&defaults) {
        return None;
    }
    if let Some(arguments) = overrides {
        args.truncate(1);
        args.extend_from_slice(arguments);
    }
    Some((command, args))
}

fn read_pin(
    content: std::io::Result<String>,
    overrides: Option<&[String]>,
) -> zed::Result<Option<(String, Vec<String>)>> {
    match content {
        Ok(text) => registered_command(&text, overrides)
            .map(Some)
            .ok_or_else(|| {
                "Invalid server.json. Run `npx loadwise editor setup --editor zed` again."
                    .to_owned()
            }),
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok(None),
        Err(error) => Err(format!("Cannot read server.json: {error}")),
    }
}

fn override_env(
    env: &mut Vec<(String, String)>,
    extra: std::collections::HashMap<String, String>,
    windows: bool,
) {
    env.retain(|(key, _)| {
        if windows {
            !extra.keys().any(|name| name.eq_ignore_ascii_case(key))
        } else {
            !extra.contains_key(key)
        }
    });
    env.extend(extra);
}

impl zed::Extension for Loadwise {
    fn new() -> Self {
        Self
    }

    fn language_server_command(
        &mut self,
        _: &zed::LanguageServerId,
        worktree: &zed::Worktree,
    ) -> zed::Result<zed::Command> {
        let binary = LspSettings::for_worktree(SERVER_ID, worktree)
            .ok()
            .and_then(|settings| settings.binary);
        let configured_path = binary.as_ref().and_then(|binary| binary.path.clone());
        let configured_args = binary.as_ref().and_then(|binary| binary.arguments.clone());
        let server_args = configured_args.clone().unwrap_or_else(default_server_args);
        let allow_local = binary
            .as_ref()
            .and_then(|binary| binary.env.as_ref())
            .is_some_and(|env| {
                env.iter()
                    .any(|(name, value)| name == "LOADWISE_USE_PROJECT_CLI" && value == "1")
            });
        let mut env = worktree.shell_env();
        if let Some(extra) = binary.and_then(|binary| binary.env) {
            override_env(
                &mut env,
                extra,
                zed::current_platform().0 == zed::Os::Windows,
            );
        }

        // Each launch path is passed as one argument, so paths with spaces never need shell quoting.
        let (command, args) = match configured_path {
            Some(path) => server_command(worktree, vec![], Some((path, server_args)), false)
                .ok_or_else(|| SETUP_HINT.to_owned())?,
            None => {
                // A registered command pins the server. Do not silently replace a broken pin from PATH.
                let installed = read_pin(
                    std::fs::read_to_string(REGISTERED_SERVER_FILE),
                    configured_args.as_deref(),
                )?
                .or_else(|| {
                    worktree
                        .which(SERVER_ID)
                        .map(|path| (path, server_args.clone()))
                });
                server_command(worktree, server_args, installed, allow_local)
                    .ok_or_else(|| SETUP_HINT.to_owned())?
            }
        };
        Ok(zed::Command { command, args, env })
    }
}

zed::register_extension!(Loadwise);

#[cfg(test)]
mod tests {
    use super::*;
    use std::fs;
    use std::path::Path;
    use std::process::Command;

    fn launcher() -> Command {
        with_package(Path::new("missing-project"))
    }

    fn with_package(package: &Path) -> Command {
        let mut node = Command::new("node");
        node.args(["-e", LOCAL_OR_INSTALLED_LAUNCHER])
            .arg(package)
            .args([SETUP_HINT, "2", "lsp", "--stdio"]);
        node
    }

    const MANIFEST: &str =
        r#"{"name":"loadwise","version":"0.12.0","bin":{"loadwise":"local.mjs"}}"#;

    #[test]
    fn configured_arguments_replace_only_the_registered_server_arguments() {
        let content = r#"{"command":"node","args":["path with spaces/cli.js","lsp","--stdio"]}"#;
        let defaults = registered_command(content, None).unwrap();
        assert_eq!(defaults.1, ["path with spaces/cli.js", "lsp", "--stdio"]);
        let custom = ["lsp".to_owned(), "--clientProcessId=123".to_owned()];
        let (command, args) = registered_command(content, Some(&custom)).unwrap();
        assert_eq!(command, "node");
        assert_eq!(
            args,
            ["path with spaces/cli.js", "lsp", "--clientProcessId=123"]
        );
    }

    #[test]
    fn binary_environment_replaces_shell_values_with_platform_casing() {
        for windows in [true, false] {
            let mut shell = vec![
                ("PATH".to_owned(), "first".to_owned()),
                ("Path".to_owned(), "mixed".to_owned()),
                ("HOME".to_owned(), "keep".to_owned()),
            ];
            override_env(
                &mut shell,
                [("PATH".to_owned(), "override".to_owned())].into(),
                windows,
            );
            assert_eq!(shell.last().unwrap().1, "override");
            assert!(shell.iter().any(|(_, value)| value == "keep"));
            assert!(!shell.iter().any(|(_, value)| value == "first"));
            assert_eq!(shell.iter().any(|(_, value)| value == "mixed"), !windows);
        }
    }

    #[test]
    fn only_an_absent_pin_permits_path_lookup() {
        use std::io::ErrorKind;
        assert!(read_pin(Err(ErrorKind::NotFound.into()), None)
            .unwrap()
            .is_none());
        assert!(read_pin(Err(ErrorKind::PermissionDenied.into()), None).is_err());
        for invalid in [
            "{",
            "{}",
            r#"{"command":" ","args":["cli.js","lsp","--stdio"]}"#,
            r#"{"command":"node","args":[]}"#,
            r#"{"command":"node","args":[" ","lsp","--stdio"]}"#,
            r#"{"command":"node","args":["cli.js","lsp"]}"#,
            r#"{"command":"node","args":["cli.js","check","--stdio"]}"#,
        ] {
            assert!(read_pin(Ok(invalid.to_string()), None).is_err());
            assert!(read_pin(Ok(invalid.to_string()), Some(&default_server_args())).is_err());
        }
    }

    #[test]
    fn only_known_shims_need_the_node_resolver() {
        assert!(windows_shim(r"C:\Programs\npm\Loadwise.CMD"));
        assert!(windows_shim("C:/Programs/npm/loadwise.ps1"));
        assert!(!windows_shim("/usr/local/bin/loadwise"));
        assert!(!windows_shim("node.exe"));
    }

    #[test]
    fn invalid_packages_do_not_launch_local_scripts() {
        let root = std::env::temp_dir().join(format!("zed invalid {}", std::process::id()));
        let package = root.join(LOCAL_PACKAGE);
        fs::create_dir_all(&package).unwrap();
        fs::write(package.join("local.mjs"), "console.log('local')").unwrap();
        fs::write(root.join("outside.mjs"), "console.log('outside')").unwrap();
        for manifest in [
            MANIFEST.replace("0.12.0", "broken"),
            MANIFEST.replace("0.12.0", "0.5.9"),
            MANIFEST.replace("0.12.0", "0.6.0-beta"),
            MANIFEST.replace("\"bin\"", r#""engines":{"node":"<1"},"bin""#),
            MANIFEST.replacen("loadwise", "other", 1),
            MANIFEST.replace("local.mjs", "../../outside.mjs"),
            MANIFEST.replace("local.mjs", "."),
        ] {
            fs::write(package.join("package.json"), manifest).unwrap();
            let output = with_package(&package)
                .args(["node", "-e", "console.log('fallback')"])
                .output()
                .unwrap();
            assert!(output.status.success(), "{:?}", output.stderr);
            assert_eq!(String::from_utf8_lossy(&output.stdout).trim(), "fallback");
        }
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn incomplete_install_falls_back_but_runtime_failure_does_not() {
        let root = std::env::temp_dir().join(format!("zed incomplete {}", std::process::id()));
        fs::create_dir(&root).unwrap();
        let cli = root.join("local.mjs");
        fs::write(root.join("package.json"), MANIFEST).unwrap();
        let launch = || {
            with_package(&root)
                .args(["node", "-e", "console.log('fallback')"])
                .output()
                .unwrap()
        };
        fs::write(&cli, "import './missing.mjs';").unwrap();
        let incomplete = launch();
        fs::write(root.join("dependency.cjs"), "require('./missing.cjs');").unwrap();
        fs::write(&cli, "import './dependency.cjs';").unwrap();
        let common_js = launch();
        fs::write(&cli, "throw new Error('runtime failure')").unwrap();
        let failed = launch();
        fs::write(
            &cli,
            "console.log('started'); await import('./missing.mjs');",
        )
        .unwrap();
        let started = launch();
        fs::remove_dir_all(root).unwrap();
        for output in [incomplete, common_js] {
            assert!(
                output.status.success(),
                "{}",
                String::from_utf8_lossy(&output.stderr)
            );
            assert_eq!(String::from_utf8_lossy(&output.stdout).trim(), "fallback");
        }
        assert!(!failed.status.success());
        assert!(failed.stdout.is_empty());
        assert!(String::from_utf8_lossy(&failed.stderr).contains("runtime failure"));
        assert!(!started.status.success());
        assert_eq!(String::from_utf8_lossy(&started.stdout).trim(), "started");
    }

    #[test]
    fn prerelease_and_upper_bound_follow_the_registered_server_version() {
        let root = std::env::temp_dir().join(format!("zed version {}", std::process::id()));
        let package = root.join(LOCAL_PACKAGE);
        let server_dir = root.join("server");
        let server_bin = server_dir.join("dist").join("bin");
        fs::create_dir_all(&package).unwrap();
        fs::create_dir_all(&server_bin).unwrap();
        fs::write(package.join("local.mjs"), "console.log('local')").unwrap();
        fs::write(
            server_dir.join("package.json"),
            r#"{"name":"loadwise","version":"0.13.0-rc.1"}"#,
        )
        .unwrap();
        let server_script = server_bin.join("loadwise.js");
        fs::write(&server_script, "console.log('fallback')").unwrap();
        let run = |manifest: &str| {
            fs::write(package.join("package.json"), manifest).unwrap();
            let output = with_package(&package)
                .arg("node")
                .arg(&server_script)
                .args(["lsp", "--stdio"])
                .output()
                .unwrap();
            assert!(output.status.success(), "{:?}", output.stderr);
            String::from_utf8_lossy(&output.stdout).trim().to_owned()
        };
        assert_eq!(run(&MANIFEST.replace("0.12.0", "0.13.0-rc.1")), "local");
        assert_eq!(run(&MANIFEST.replace("0.12.0", "0.9.0-rc.1")), "local");
        assert_eq!(run(&MANIFEST.replace("0.12.0", "0.13.0")), "local");
        assert_eq!(run(&MANIFEST.replace("0.12.0", "0.13.0-rc.2")), "fallback");
        assert_eq!(run(&MANIFEST.replace("0.12.0", "0.14.0")), "fallback");
        assert_eq!(run(&MANIFEST.replace("0.12.0", "1.0.0")), "fallback");
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn pinned_and_source_packages_must_have_an_executable_engine() {
        let root = std::env::temp_dir().join(format!("zed engine {}", std::process::id()));
        let package = root.join(LOCAL_PACKAGE);
        fs::create_dir_all(&package).unwrap();
        fs::write(package.join("local.mjs"), "console.log('local')").unwrap();
        let pinned = MANIFEST.replace(
            r#""bin""#,
            r#""loadwiseEngine":{"sha256":{"linux-x64":"deadbeef"}},"bin""#,
        );
        let source = MANIFEST.replace("0.12.0", "0.13.0").replace(
            r#""bin""#,
            r#""scripts":{"build:engine":"node build.mjs"},"bin""#,
        );
        let run = |manifest: &str, override_engine: bool| {
            fs::write(package.join("package.json"), manifest).unwrap();
            let mut command = with_package(&package);
            if override_engine {
                command.env("LOADWISE_ENGINE_BINARY", root.join("custom-engine"));
            } else {
                command.env_remove("LOADWISE_ENGINE_BINARY");
            }
            let output = command
                .args(["node", "-e", "console.log('fallback')"])
                .output()
                .unwrap();
            assert!(output.status.success(), "{:?}", output.stderr);
            String::from_utf8_lossy(&output.stdout).trim().to_owned()
        };
        assert_eq!(run(&pinned, false), "fallback");
        assert_eq!(run(&source, false), "fallback");
        assert_eq!(run(&source, true), "local");
        let binary_name = if cfg!(windows) {
            "loadwise-engine.exe"
        } else {
            "loadwise-engine"
        };
        let engine_dir = package.join("engine").join("bin");
        fs::create_dir_all(&engine_dir).unwrap();
        fs::write(engine_dir.join(binary_name), "").unwrap();
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mut perms = fs::metadata(engine_dir.join(binary_name))
                .unwrap()
                .permissions();
            perms.set_mode(0o755);
            fs::set_permissions(engine_dir.join(binary_name), perms).unwrap();
        }
        assert_eq!(run(&pinned, false), "local");
        assert_eq!(run(&source, false), "local");
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn engines_node_range_works_without_semver_dependency() {
        let root = std::env::temp_dir().join(format!("zed engines {}", std::process::id()));
        let package = root.join(LOCAL_PACKAGE);
        fs::create_dir_all(&package).unwrap();
        fs::write(package.join("local.mjs"), "console.log('local')").unwrap();
        let run = |node_range: &str| {
            let manifest = MANIFEST.replace(
                r#""bin""#,
                &format!(r#""engines":{{"node":"{node_range}"}},"bin""#),
            );
            fs::write(package.join("package.json"), manifest).unwrap();
            let output = with_package(&package)
                .args(["node", "-e", "console.log('fallback')"])
                .output()
                .unwrap();
            assert!(output.status.success(), "{:?}", output.stderr);
            String::from_utf8_lossy(&output.stdout).trim().to_owned()
        };
        // No node_modules/semver exists in this isolated temp directory. An impossible half keeps each case independent of
        // the Node version running the test.
        for accepted in [
            "",
            "*",
            ">=20.0.0",
            ">= 20.0.0",
            ">=1.0.0 <999.0.0",
            ">1 <=999",
            "1 - 999",
            "<1.0.0 || >=20.0.0",
            "^998 || >=20",
        ] {
            assert_eq!(run(accepted), "local", "{accepted}");
        }
        for rejected in [
            ">=999.0.0",
            "^998 || >=999",
            "999.x",
            "~999.1",
            ">999",
            "<=1",
            "1 - 2",
            "not-a-range",
        ] {
            assert_eq!(run(rejected), "fallback", "{rejected}");
        }
        assert_eq!(run("<1.0.0"), "fallback");
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn invalid_executable_reports_the_launch_error() {
        let output = launcher()
            .arg(Path::new(env!("CARGO_MANIFEST_DIR")).join("Cargo.toml"))
            .output()
            .unwrap();
        assert!(!output.status.success());
        let error = String::from_utf8_lossy(&output.stderr);
        assert!(error.contains("Cargo.toml"), "{error}");
        assert!(!error.contains(SETUP_HINT));
    }

    #[test]
    fn missing_install_explains_setup_on_stderr() {
        let output = launcher().output().unwrap();
        assert_eq!(output.status.code(), Some(1));
        assert!(output.stdout.is_empty());
        assert_eq!(String::from_utf8_lossy(&output.stderr).trim(), SETUP_HINT);
    }

    #[cfg(windows)]
    #[test]
    fn windows_global_shims_use_only_the_matching_installation() {
        let root = std::env::temp_dir().join(format!("zed globals {}", std::process::id()));
        let command = || {
            let mut node = launcher();
            node.env("LOCALAPPDATA", &root)
                .env("USERPROFILE", &root)
                .env_remove("BUN_INSTALL")
                .env("PNPM_HOME", root.join("custom pnpm"));
            node
        };
        for (bin, prefix) in [
            ("Yarn/bin", "Yarn/Data/global"),
            (".bun/bin", ".bun/install/global"),
            ("custom pnpm/bin", "custom pnpm/global/5"),
        ] {
            let package = root.join(prefix).join(LOCAL_PACKAGE);
            fs::create_dir_all(&package).unwrap();
            fs::write(package.join("package.json"), MANIFEST).unwrap();
            fs::write(package.join("local.mjs"), format!("console.log('{bin}')")).unwrap();
            let output = command()
                .arg(root.join(bin).join("loadwise.ps1"))
                .output()
                .unwrap();
            assert!(output.status.success(), "{:?}", output.stderr);
            assert_eq!(String::from_utf8_lossy(&output.stdout).trim(), bin);
        }
        let missing = command()
            .arg(root.join("other/bin/loadwise.cmd"))
            .output()
            .unwrap();
        assert!(!missing.status.success());
        assert!(missing.stdout.is_empty());
        fs::remove_dir_all(root).unwrap();
    }

    #[cfg(windows)]
    #[test]
    fn windows_shims_run_the_node_entry_without_shell_expansion() {
        let root = std::env::temp_dir().join(format!("zed loadwise {}", std::process::id()));
        fs::create_dir(&root).unwrap();
        for (folder, prefix) in [("npm", ""), ("pnpm", "global/5")] {
            let bin = root.join(folder);
            let package = bin.join(prefix).join(LOCAL_PACKAGE);
            fs::create_dir_all(&package).unwrap();
            fs::write(package.join("package.json"), MANIFEST).unwrap();
            let cli = package.join("local.mjs");
            fs::write(&cli, "console.log(process.argv[2])").unwrap();
            let argument = "space & %PATH%";
            let output = launcher()
                .arg(bin.join("loadwise.cmd"))
                .arg(argument)
                .output()
                .unwrap();
            assert!(output.status.success(), "{:?}", output.stderr);
            assert_eq!(String::from_utf8_lossy(&output.stdout).trim(), argument);
        }
        fs::remove_dir_all(root).unwrap();
    }
}

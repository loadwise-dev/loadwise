use zed_extension_api::{self as zed, settings::LspSettings};

const SERVER_ID: &str = "loadwise";
const PROJECT_MANIFEST: &str = "package.json";
const DEPENDENCY_FIELDS: [&str; 3] = ["dependencies", "devDependencies", "optionalDependencies"];
const LOCAL_CLI: &str = "node_modules/loadwise/dist/bin/loadwise.js";
const REGISTERED_SERVER_FILE: &str = "server.json";
// Zed cannot see whether an unindexed `node_modules` holds the CLI, so Node checks at launch and
// falls back to the installed server when the declared dependency is not installed.
const LOCAL_OR_INSTALLED_LAUNCHER: &str = r#"
const fs = require('node:fs');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { pathToFileURL } = require('node:url');
const [cli, hint, count, ...rest] = process.argv.slice(1);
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
function installedCli(command) {
    // Resolve known npm and pnpm layouts without evaluating a shell shim or its arguments.
    const folder = path.dirname(command);
    const roots = path.basename(folder) === '.bin'
        ? [path.dirname(folder)]
        : [path.join(folder, 'node_modules'), path.join(folder, 'global/5/node_modules')];
    return roots.map(root => path.join(root, 'loadwise/dist/bin/loadwise.js')).find(file => fs.existsSync(file));
}
async function launch() {
    if (fs.existsSync(cli)) {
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
        spawn(command, args, { stdio: 'inherit', windowsHide: true })
            .on('error', spawnFailed)
            .on('exit', code => process.exit(code ?? 1));
    } catch (error) {
        spawnFailed(error);
    }
}
launch().catch(error => failed(error?.message ?? String(error)));
"#;
const SETUP_HINT: &str = "Loadwise language server not found. Run `npx loadwise editor setup --editor zed`, add loadwise to the project's devDependencies or set lsp.loadwise.binary.path in Zed settings.";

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

/// Runs the project's own Loadwise CLI through Node so the same launch works on every
/// platform, including Windows where `node_modules/.bin/loadwise` is a shell shim. The launch
/// falls back to an installed server when the local CLI is missing, for example before
/// `npm install`, and otherwise prints the setup hint instead of Node's "Cannot find module".
fn project_local_command(
    worktree: &zed::Worktree,
    server_args: Vec<String>,
    installed: Option<(String, Vec<String>)>,
) -> Option<(String, Vec<String>)> {
    if !declares_loadwise(worktree) {
        return None;
    }
    let node = worktree
        .which("node")
        .or_else(|| zed::node_binary_path().ok())?;
    let cli = format!(
        "{}/{}",
        worktree.root_path().trim_end_matches(['/', '\\']),
        LOCAL_CLI
    );
    let mut args = vec![
        "-e".to_owned(),
        LOCAL_OR_INSTALLED_LAUNCHER.to_owned(),
        cli,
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

/// Reads the user-level server that `loadwise editor setup --editor zed` records in this
/// extension's work directory, the only host directory a Zed extension can read.
fn registered_command() -> Option<(String, Vec<String>)> {
    let content = std::fs::read_to_string(REGISTERED_SERVER_FILE).ok()?;
    let server: zed::serde_json::Value = zed::serde_json::from_str(&content).ok()?;
    let command = server.get("command")?.as_str()?.to_owned();
    let args = server
        .get("args")?
        .as_array()?
        .iter()
        .map(|argument| argument.as_str().map(str::to_owned))
        .collect::<Option<Vec<_>>>()?;
    Some((command, args))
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
        let server_args = binary
            .as_ref()
            .and_then(|binary| binary.arguments.clone())
            .unwrap_or_else(default_server_args);
        let mut env = worktree.shell_env();
        if let Some(extra) = binary.and_then(|binary| binary.env) {
            env.extend(extra);
        }

        // Each launch path is passed as one argument, so paths with spaces never need shell quoting.
        let (command, args) = match configured_path {
            Some(path) => (path, server_args),
            None => {
                // A registered command pins the server. Do not silently replace a broken pin from PATH.
                let installed = registered_command().or_else(|| {
                    worktree
                        .which(SERVER_ID)
                        .map(|path| (path, server_args.clone()))
                });
                project_local_command(worktree, server_args, installed.clone())
                    .or(installed)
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
        with_cli(Path::new("missing-project-cli.js"))
    }

    fn with_cli(cli: &Path) -> Command {
        let mut node = Command::new("node");
        node.args(["-e", LOCAL_OR_INSTALLED_LAUNCHER])
            .arg(cli)
            .args([SETUP_HINT, "2", "lsp", "--stdio"]);
        node
    }

    #[test]
    fn incomplete_install_falls_back_but_runtime_failure_does_not() {
        let root = std::env::temp_dir().join(format!("zed incomplete {}", std::process::id()));
        fs::create_dir(&root).unwrap();
        let cli = root.join("local.mjs");
        let launch = || {
            with_cli(&cli)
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
    fn windows_shims_run_the_node_entry_without_shell_expansion() {
        let root = std::env::temp_dir().join(format!("zed loadwise {}", std::process::id()));
        fs::create_dir(&root).unwrap();
        for (folder, prefix) in [("npm", ""), ("pnpm", "global/5")] {
            let bin = root.join(folder);
            let cli = bin.join(prefix).join(LOCAL_CLI);
            fs::create_dir_all(cli.parent().unwrap()).unwrap();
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

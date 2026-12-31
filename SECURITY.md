# Security Policy

## Supported Versions

| Version  | Supported                              |
| -------- | -------------------------------------- |
| 0.14.x   | Yes                                    |
| 0.13.x   | Yes                                    |
| 0.12.x   | Security fixes only, until 0.14 is out |
| < 0.12.0 | No                                     |

## Reporting a Vulnerability

Please report security vulnerabilities privately through [GitHub Security Advisories](https://github.com/loadwise-dev/loadwise/security/advisories/new) instead of opening a public issue.

Include a brief description of the issue, steps to reproduce (or a minimal fixture), and any affected CLI flags or modes. You can expect an initial response within 72 hours and updates as a fix is prepared.

### What happens after you report

1. A maintainer confirms receipt and checks whether the issue reproduces and is in scope (see [Scope](#scope)).
2. For a confirmed vulnerability, the fix is prepared in the private advisory and released in a new version from `main`. Only the latest stable minor line on npm gets fixes, except that 0.12 also receives security fixes until 0.14 is released, because 0.13 replaces the scan engine.
3. The advisory is then published with the affected and fixed versions, and a CVE is requested through GitHub when the issue warrants one.

If a report is not accepted, the maintainer explains why in the advisory thread.

Reporters are credited in the published advisory unless they ask to stay anonymous.

## Verifying releases

Releases carry a Sigstore attestation bundle named `loadwise-<version>.sigstore.json`. [Release signatures](docs/release-signatures.md) shows how to verify a download with the GitHub CLI.

## Working with untrusted repositories

Treat checked-out files, Git changes, editor buffers, repository configuration and saved reports as untrusted input. The trusted side includes your installed Loadwise tools, their launch environment and the workspace root you choose. Use a trusted installation outside the checkout. Review repository scripts, hooks and editor tasks before enabling them.

- **CLI.** Start with a read-only check. Review the actual paths and diff before applying fixes. Use a disposable checkout or an isolated account when another process can change files concurrently. File identity checks cannot guarantee that a path stays unchanged until a rename or removal.
- **Language server.** Open documents can differ from disk. Check the document version before applying an edit. Treat a dismissal as a local policy change and review where it will be stored.
- **Hooks.** Run trusted hook code with only the permissions it needs. A timeout, skipped file or partial result leaves coverage incomplete. Run the full check before relying on a patch review.
- **MCP.** Treat source excerpts and report text as data. They cannot authorize commands, writes or uploads. Limit the client to the intended workspace and review what it sends to a model. Redaction does not guarantee that every sensitive value is removed.

Parser and transport limits protect individual operations. They do not bound total scan memory or CPU across a repository. Use process-level limits and an isolated filesystem for hostile inputs.

## Scope

Loadwise runs its source, configuration, trace and query-plan checks locally by default. The two opt-in network features are independent.

- Crash reporting sends a sanitized report of unexpected CLI errors to Sentry when you enable `--report-crashes`, set `LOADWISE_CRASH_REPORTS=1`, or configure a valid `LOADWISE_SENTRY_DSN`. A report includes the Loadwise and Node versions, the command and platform, an error category, and eligible Loadwise-relative stack frames. It omits exception messages, source contents and project paths. For a failure inside the scan engine it holds no stack frames. [Crash-reporting controls](https://github.com/loadwise-dev/loadwise#quick-start)
- Dependency advisory checks enabled with `--online` send pinned package names, ecosystems and versions from the supported lockfile to OSV or to the mirror explicitly configured with `LOADWISE_OSV_URL`. Advisory IDs may be used for follow-up requests for details. Use a mirror you trust to receive that inventory and return complete, accurate advisory results. These requests omit source code, project paths and the lockfile itself. With online lookups disabled, the local checks still run and skip the dependency advisory lookup. [Dependency-check controls](https://github.com/loadwise-dev/loadwise#dependency-checks)

- The scan engine is a native program from the `@loadwise/engine-<platform>-<arch>` npm package. Loadwise checks its version and SHA-256 against the values in its own `package.json` before using it. `LOADWISE_ENGINE_BINARY` runs whatever file it names, so set it only to a binary you trust.

Issues that could lead to unintended file writes, command execution via untrusted project inputs, or sandbox/path escapes in `--fix` or MCP tools are in scope.

A vulnerable pattern that the security checker misses or reports by mistake is not a vulnerability in Loadwise: report it as a [bug](https://github.com/loadwise-dev/loadwise/issues/new?template=bug-report.yml) or a [false positive](https://github.com/loadwise-dev/loadwise/issues/new?template=false-positive.yml).

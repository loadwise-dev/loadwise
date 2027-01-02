# Roadmap: December 2026 to December 2027

Loadwise is pre-1.0. This roadmap states what the project intends to work on over the next 12 months and what it does not intend to do. It is a statement of direction, not a promise of dates. Changes to it go through a pull request like any other change ([GOVERNANCE.md](GOVERNANCE.md)).

## Intended work

1. **Detection quality per checker.** Target at least 90% labelled precision for each of performance, reliability, maintainability, security and accessibility while preserving recall ([AGENTS.md](AGENTS.md)). The 80% rule floor applies to rules with at least ten labelled default findings, subject to [recorded exceptions](bench/corpus/precision-floor-exceptions.json). The 0.9.0 release took a one-time exception to these gates (performance precision 87.3%, 81 of 85 runs completed). The [0.14.0 accuracy report](bench/corpus/reviews/0.14.0.md) covers default findings on reviewed code for four checkers, and the [0.13 development build review](bench/corpus/reviews/0.13-candidate.md) has the 28 December 2026 blind evaluation across 180 unseen projects. Recovering remaining coverage gaps and addressing confirmed errors remain priorities. [False-positive reports](https://github.com/loadwise-dev/loadwise/issues/203) feed this work.
2. **Faster repeat scans.** Reduce repeat work in pre-commit hooks, editors and CI. Changed-line scans (`--staged`, `--uncommitted`, `--changed-since`) filter findings and may still analyze the whole project. Keep changed-line results consistent with full scans.
3. **Infrastructure and CI configuration checks.** The security checks now read GitHub Actions workflows and composite actions (script injection, `pull_request_target` checkouts of pull request code and unpinned actions), GitLab CI, Azure Pipelines, CircleCI and Bitbucket Pipelines files, Jenkinsfiles, Terraform, Nginx and Apache configuration, static hosting configuration and `package.json` scripts, besides Dockerfiles (now also checked for `npm install` where `npm ci` applies), Compose files and Kubernetes manifests ([docs/infrastructure-coverage.mdx](https://github.com/loadwise-dev/loadwise/blob/main/docs/infrastructure-coverage.mdx)). Next: more Dockerfile, Kubernetes and Compose hardening settings.
4. **Frontend coverage.** Widen static markup coverage for accessibility and rendering performance across React, Vue, Svelte, Angular, Astro and HTML templates, following the 0.9.0 additions. Search-indexing checks now exist: a site-wide `noindex`, missing route metadata and client-fetched page content in Next.js apps, and click-only navigation without a crawlable link.
5. **Fixes that need less review.** Add generated edits where the evidence supports one exact change, and keep the fix pipeline's type check and review marking for the rest.
6. **Editor and agent workflow.** Improve LSP hovers, inline recommendations and the agent verification loop (`loadwise agent verify`).
7. **Toward 1.0.** Stabilize rule IDs, CLI flags, the JSON report and the config schema, which can still change in a minor release today.

## Not planned

- **Runtime agents or APM.** Loadwise analyzes source, configuration, trace files and query plans. It does not instrument or run inside your application.
- **A hosted service.** Analysis runs on your machine or your CI runner. There is no Loadwise server that receives source code, and none is planned.
- **Applying unreviewed fixes.** `loadwise fix` previews by default. Writing requires an explicit edit mode. `--all` includes eligible review-marked edits. Edits marked `requiresExplicitSelection` need an individual `--id` or approval in `--interactive`.
- **Executing the scanned project.** Checks read files and parse them. They do not run the project's code, tests or build scripts (see [docs/security-assurance.md](docs/security-assurance.md) for the documented exceptions).
- **Full analysis of other languages.** The type-aware checkers cover TypeScript and JavaScript only. The smaller set of ast-grep rules in `polyglot/` covers Python, Go, Java, C#, Rust, Kotlin, PHP and Ruby. Maintainability also covers C and C++. No type-aware analysis for those languages is planned.

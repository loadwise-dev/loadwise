// `loadwise rel contracts ...`: breaking API changes against a git ref. Reads files and git
// history only.
import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';

import { compareDto, controllerTypeUsages } from './dto.js';
import { OperationDocumentError, compareGraphql } from './graphql.js';
import {
  OpenApiSymlinkError,
  changedSince,
  insideNodeModules,
  listBaselineFiles,
  listProjectFiles,
  readAtBase,
  readManyAtBase,
  readOpenApiAtBase,
  trpcBaselineCandidates,
} from './git-files.js';
import { compareOpenApi } from './openapi.js';
import { cacheContractReads, readProjectDocument } from './contract-reads.js';
import { compareProtobuf, protobufRpcNames } from './protobuf.js';
import { compareTrpc, hasTrpcInitializerImport, traceBaselineTrpcModules } from './trpc.js';
import { movedTrpcExports } from './trpc-moves.js';
import { assignFindingIds } from '../cli/finding-ids.js';
import { findingLabel } from '../cli/finding-text.js';
import { findProjectRoot } from '../schema/context.js';
import { loadSettings } from '../../shared/config.js';
import { annotateImpact, filterMinImpact, parseMinImpact } from '../../shared/reporting/impact-levels.js';
import { printTerminalLine, terminalSafe } from '../../shared/system/terminal-safe.js';
import { reportTextFindings } from '../../shared/reporting/automatic-fix-signal.js';
import { impactByRule } from '../../reliability/rule-ids.js';
import { discoverWorkspaces } from '../../shared/workspaces.js';
import type { Finding } from '../../shared/types.js';
import type {
  ContractCompare,
  ContractFinding,
  ContractRole,
  ContractSide,
  ModuleReader,
  ModuleSource,
} from '../types/contract-findings.js';
import { relativePosix, toPosixPath } from '../../shared/system/posix-path.js';

/** What the comparers need to know about the repository and the run. */
interface ContractContext {
  cwd: string;
  base: string;
  changed: Set<string>;
  deleted: Set<string>;
  includesFile: (file: string) => boolean;
  forbidsUnknownInput: boolean;
  /** Set when a changed GraphQL or DTO file could not be compared. */
  incomplete: boolean;
}

/**
 * A DTO class a changed controller uses, with every role (input, output) the controllers give it.
 */
interface DtoUsage {
  file: string;
  name: string;
  roles: Set<ContractRole>;
}

interface CheckContractsInput {
  cwd: string;
  ref: string;
  reportRoot?: string;
  includesFile?: (file: string) => boolean;
}

interface ContractsResult {
  scannedFiles: number;
  findings: Finding[];
  incomplete?: true;
}

type LoadedSettings = ReturnType<typeof loadSettings>;

const usage = `Usage:
  loadwise rel contracts [--changed-since <git-ref>] [--json] [--min-impact <level>] [--ignore <rule-id>] [--workspace <name|path>] [--loadwise-config <file>]

Compares the working tree with the merge base of <git-ref> (default HEAD) and flags changes that break API clients:
  OpenAPI/Swagger JSON or YAML, GraphQL SDL, Protobuf, statically composed tRPC routers, and NestJS controller @Body and return classes.
Removed or required-now inputs behind a version bump (a new /v2 next to a kept /v1) are not flagged.
Reads files and git history only; never uses the network.
Exit codes: 0 no breaking changes, 1 breaking changes found, 2 incomplete comparison or invalid input/configuration.`;

const openApiNames = new Set([
  'openapi.json',
  'swagger.json',
  'openapi.yaml',
  'openapi.yml',
  'swagger.yaml',
  'swagger.yml',
]);

function parseOptions(argv: string[]) {
  const { values, positionals } = parseArgs({
    args: argv,
    allowPositionals: true,
    options: {
      help: { type: 'boolean', short: 'h' },
      'changed-since': { type: 'string', default: 'HEAD' },
      json: { type: 'boolean', default: false },
      'min-impact': { type: 'string' },
      'loadwise-config': { type: 'string' },
      ignore: { type: 'string', multiple: true, default: [] },
      workspace: { type: 'string', multiple: true, default: [] },
      // `check` runs this command in the scanned directory but reports paths from its own working
      // directory.
      'report-root': { type: 'string' },
    },
  });
  if (positionals.length) throw new Error('contracts takes no paths; run it from the project folder.');
  return values;
}

function comparison(context: ContractContext, file: string, compare: ContractCompare) {
  const oldText = readAtBase(context.base, file, context.cwd);
  if (oldText === null) return [];
  try {
    return compare(oldText, fs.readFileSync(path.join(context.cwd, file), 'utf8')).map((finding) => ({
      ...finding,
      file,
    }));
  } catch (error) {
    if (!(error instanceof OperationDocumentError)) {
      context.incomplete = true;
      console.error(terminalSafe(`Skipped ${file}: ${error instanceof Error ? error.message : String(error)}`));
    }
    return [];
  }
}

function documentFindings(context: ContractContext, file: string) {
  const name = path.posix.basename(file);
  if (/\.(graphql|gql)$/.test(name)) return comparison(context, file, compareGraphql);
  return [];
}

function openApiFindings(context: ContractContext, projectFiles: Set<string>, inScope: (file: string) => boolean) {
  const root = fs.realpathSync.native(context.cwd);
  const readDependency = cacheContractReads((side, file) =>
    side === 'old'
      ? readOpenApiAtBase(context.base, file, context.cwd)
      : projectFiles.has(file)
        ? readProjectDocument(root, file)
        : null,
  );
  const findings: (ContractFinding & { file: string })[] = [];
  let compared = 0;
  let incomplete = false;
  for (const file of projectFiles) {
    if (!openApiNames.has(path.posix.basename(file)) || !inScope(file) || context.deleted.has(file)) continue;
    let affected = context.changed.has(file);
    let dependencyCoverageUnknown = false;
    const unresolved = new Set<string>();
    try {
      const oldText = readOpenApiAtBase(context.base, file, context.cwd);
      if (oldText === null) continue;
      const newText = readProjectDocument(root, file);
      if (newText === null) throw new Error('document is outside the project or is not a regular file');
      const comparedFindings = compareOpenApi(oldText, newText, {
        entryFile: file,
        readDocument(side, dependency) {
          affected ||= context.changed.has(dependency) || context.deleted.has(dependency);
          if (insideNodeModules(dependency) || dependency.split('/').includes('.git')) return null;
          try {
            return readDependency(side, dependency);
          } catch (error) {
            if (error instanceof OpenApiSymlinkError) unresolved.add(error.message);
            throw error;
          }
        },
        onUnresolved(side, fromFile, reference, reason, dependencyCoverage) {
          dependencyCoverageUnknown ||= dependencyCoverage === 'unknown';
          const version = side === 'old' ? 'comparison base' : 'working tree';
          const referenceLocation = `${fromFile} refers to ${JSON.stringify(reference)} in the ${version}`;
          unresolved.add(reason ? `${referenceLocation} (${reason})` : referenceLocation);
        },
        reportFindings: () => affected && !unresolved.size,
      });
      if (!affected && !dependencyCoverageUnknown) continue;
      compared++;
      if (unresolved.size) {
        incomplete = true;
        console.error(
          terminalSafe(`Skipped ${file}: incomplete OpenAPI comparison: cannot resolve ${[...unresolved].join('; ')}`),
        );
        continue;
      }
      findings.push(...comparedFindings.map((finding) => ({ ...finding, file: finding.file ?? file })));
    } catch (error) {
      // A broken entry could reference a changed file. Without a readable entry that cannot be ruled out.
      incomplete = true;
      console.error(
        terminalSafe(
          `Skipped ${file}: incomplete OpenAPI comparison: ${error instanceof Error ? error.message : String(error)}`,
        ),
      );
    }
  }
  return { findings, compared, incomplete };
}

function resolveDtoFile(controllerFile: string, specifier: string | null, cwd: string) {
  if (!specifier?.startsWith('.')) return null;
  const base = path.posix.join(path.posix.dirname(controllerFile), specifier);
  return [`${base}.ts`, `${base}/index.ts`].find((candidate) => fs.existsSync(path.join(cwd, candidate))) ?? null;
}

// The module a relative import names, from the working tree or from the base commit.
function readModule(
  context: ContractContext,
  side: ContractSide,
  fromFile: string,
  specifier: string,
): ModuleSource | null {
  if (!specifier.startsWith('.')) return null;
  const base = path.posix.join(path.posix.dirname(fromFile), specifier);
  for (const file of [`${base}.ts`, `${base}/index.ts`]) {
    const text =
      side === 'old'
        ? readAtBase(context.base, file, context.cwd)
        : fs.existsSync(path.join(context.cwd, file)) && fs.readFileSync(path.join(context.cwd, file), 'utf8');
    if (typeof text === 'string') return { file, text };
  }
  return null;
}

// Syntactic: a ValidationPipe constructed with `forbidNonWhitelisted: true` anywhere in the project
// (global pipe, APP_PIPE provider or @UsePipes), so a removed request property now fails requests
// that still send it.
function projectForbidsUnknownInput(context: ContractContext, files: readonly string[]) {
  const pattern = /new ValidationPipe\(\s*\{[\s\S]{0,600}?forbidNonWhitelisted\s*:\s*true/;
  return files.some((file) => {
    if (!file.endsWith('.ts') || file.endsWith('.spec.ts')) return false;
    const text = fs.readFileSync(path.join(context.cwd, file), 'utf8');
    return text.includes('forbidNonWhitelisted') && pattern.test(text);
  });
}

// A DTO file is worth comparing when it, or a relative module it imports (a base class), changed.
function isOrImportsChanged(context: ContractContext, file: string) {
  if (context.changed.has(file)) return true;
  const text = fs.readFileSync(path.join(context.cwd, file), 'utf8');
  return [...text.matchAll(/\bfrom\s+(['"])(\.[^'"\r\n]*)\1/g)].some(({ 2: specifier }) => {
    const imported = resolveDtoFile(file, specifier, context.cwd);
    return imported !== null && context.changed.has(imported);
  });
}

// Each class is judged once per file, with every role (input, output) any controller gives it.
function dtoClassUsages(context: ContractContext, controllerFile: string) {
  const usages = new Map<string, DtoUsage>();
  const text = fs.readFileSync(path.join(context.cwd, controllerFile), 'utf8');
  for (const { name, role, specifier } of controllerTypeUsages(text)) {
    const file = specifier === null ? controllerFile : resolveDtoFile(controllerFile, specifier, context.cwd);
    if (!file || !context.includesFile(file)) continue;
    if (!(context.changed.has(controllerFile) || isOrImportsChanged(context, file))) continue;
    const key = `${file}\0${name}`;
    const usage = usages.get(key) ?? { file, name, roles: new Set<ContractRole>() };
    usage.roles.add(role);
    usages.set(key, usage);
  }
  return [...usages.values()];
}

function controllerFindings(context: ContractContext, controllerFiles: string[]) {
  const classes = new Map<string, DtoUsage>();
  for (const controllerFile of controllerFiles) {
    for (const usage of dtoClassUsages(context, controllerFile)) {
      const key = `${usage.file}\0${usage.name}`;
      const merged = classes.get(key) ?? usage;
      usage.roles.forEach((role) => merged.roles.add(role));
      classes.set(key, merged);
    }
  }
  return [...classes.values()].flatMap(({ file, name, roles }) =>
    comparison(context, file, (oldText, newText) =>
      compareDto(oldText, newText, name, roles, {
        file,
        forbidsUnknownInput: context.forbidsUnknownInput,
        readModule: (side, fromFile, specifier) => readModule(context, side, fromFile, specifier),
      }),
    ),
  );
}

function excludedContractPath(file: string): boolean {
  const segments = file.toLowerCase().split('/');
  return (
    path.win32.isAbsolute(file) ||
    file.includes('\\') ||
    segments.includes('..') ||
    segments.includes('.git') ||
    segments.includes('node_modules')
  );
}

function readProjectFile(context: ContractContext, side: ContractSide, file: string): string | null {
  if (excludedContractPath(file)) return null;
  if (side === 'old') return readAtBase(context.base, file, context.cwd);
  try {
    const absolute = fs.realpathSync(path.join(context.cwd, file));
    const relative = path.relative(fs.realpathSync(context.cwd), absolute);
    if (!relative || excludedContractPath(toPosixPath(relative))) return null;
    return fs.statSync(absolute).isFile() ? fs.readFileSync(absolute, 'utf8') : null;
  } catch {
    return null;
  }
}

function changedContractFile(context: ContractContext, file: string): boolean {
  return context.changed.has(file) || context.deleted.has(file);
}

function movedProtobufRpcs(
  context: ContractContext,
  files: readonly string[],
  baseline: ReadonlySet<string>,
  read: ReturnType<typeof cacheContractReads>,
  unavailable: (file: string, error: unknown) => void,
) {
  const evidence = new Map<string, { name: string; origins: string[]; destinations: string[] }>();
  for (const file of files) {
    if (!changedContractFile(context, file)) continue;
    const source = context.deleted.has(file) ? '' : read('new', file);
    if (source === null) {
      unavailable(file, 'Protobuf source is unavailable.');
      continue;
    }
    const previous = baseline.has(file) ? read('old', file) : '';
    if (previous === null) {
      unavailable(file, 'Protobuf baseline source is unavailable.');
      continue;
    }
    try {
      const existing = new Set(protobufRpcNames(previous));
      const current = new Set(protobufRpcNames(source));
      for (const name of new Set([...existing, ...current])) {
        const presentBefore = existing.has(name);
        if (presentBefore === current.has(name)) continue;
        // A matching RPC in another source tree does not prove that the original contract moved.
        const key = path.posix.dirname(file) + '\0' + name;
        const move = evidence.get(key) ?? { name, origins: [], destinations: [] };
        (presentBefore ? move.origins : move.destinations).push(file);
        evidence.set(key, move);
      }
    } catch (error) {
      unavailable(file, error);
    }
  }
  const moved = new Map<string, Set<string>>();
  for (const { name, origins, destinations } of evidence.values()) {
    if (origins.length !== 1 || destinations.length !== 1) continue;
    const names = moved.get(origins[0]) ?? new Set<string>();
    names.add(name);
    moved.set(origins[0], names);
  }
  return moved;
}

function protobufFindings(
  context: ContractContext,
  files: string[],
  scanned: Set<string>,
  baseline: ReadonlySet<string>,
  worktree: ReadonlySet<string>,
) {
  const read = cacheContractReads((side, file) => readProjectFile(context, side, file));
  let incomplete = false;
  const skipped = new Set<string>();
  const unavailable = (file: string, error: unknown) => {
    incomplete = true;
    if (skipped.has(file)) return;
    skipped.add(file);
    console.error(terminalSafe(`Skipped ${file}: ${error instanceof Error ? error.message : String(error)}`));
  };
  const movedRpcs = movedProtobufRpcs(context, files, baseline, read, unavailable);
  const findings = files.flatMap((file) => {
    if (skipped.has(file) || !baseline.has(file)) return [];
    const oldText = read('old', file);
    if (oldText === null) {
      unavailable(file, 'Protobuf baseline source is unavailable.');
      return [];
    }
    const newText = context.deleted.has(file) ? '' : read('new', file);
    if (newText === null) {
      unavailable(file, 'Protobuf source is unavailable.');
      return [];
    }
    let affected = changedContractFile(context, file);
    try {
      const compared = compareProtobuf(
        oldText,
        newText,
        file,
        (side, dependency) => {
          affected ||= changedContractFile(context, dependency);
          return read(side, dependency);
        },
        {
          movedRpcs: movedRpcs.get(file),
          exists: (side, dependency) =>
            side === 'old' ? baseline.has(dependency) : worktree.has(dependency) && !context.deleted.has(dependency),
        },
      );
      if (!affected) return [];
      scanned.add(file);
      incomplete ||= compared.unavailable.length > 0;
      for (const missing of compared.unavailable)
        console.error(terminalSafe(`Protobuf import ${missing} is unavailable for comparison in ${file}.`));
      return compared.findings.map((finding) => ({ ...finding, file }));
    } catch (error) {
      if (affected) unavailable(file, error);
      return [];
    }
  });
  return { findings, incomplete };
}

function trpcModuleReader(
  read: ReturnType<typeof cacheContractReads>,
  exists: (side: ContractSide, file: string) => boolean,
  trace?: { dependencies: Set<string>; unreadable: Set<string> },
): ModuleReader {
  return (side, fromFile, specifier) => {
    const joined = path.posix.join(path.posix.dirname(fromFile), specifier).replace(/\.[cm]?[jt]s$/, '');
    for (const candidate of [`${joined}.ts`, `${joined}/index.ts`]) {
      trace?.dependencies.add(candidate);
      const text = read(side, candidate);
      if (text !== null) return { text, file: candidate };
      // A known file cannot be treated as absent or replaced by a lower-priority index.ts.
      if (exists(side, candidate)) {
        trace?.unreadable.add(`tRPC module ${specifier} from ${fromFile} is unavailable.`);
        return null;
      }
    }
    return null;
  };
}

function trpcFindings(
  context: ContractContext,
  files: string[],
  scanned: Set<string>,
  { baseline, worktree }: { baseline: ReadonlySet<string>; worktree: ReadonlySet<string> },
  read: ReturnType<typeof cacheContractReads>,
) {
  const exists = (side: ContractSide, file: string) =>
    side === 'old' ? baseline.has(file) : worktree.has(file) && !context.deleted.has(file);
  const moved = movedTrpcExports(
    files.filter((file) => context.deleted.has(file)),
    files.filter((file) => context.changed.has(file) && !context.deleted.has(file)),
    baseline,
    read,
    trpcModuleReader(read, exists),
  );
  let incomplete = false;
  const unavailable = (file: string, reason: string) => {
    incomplete = true;
    console.error(terminalSafe(`${file}: ${reason}`));
  };
  const routerFindings = (file: string, oldText: string | null) => {
    if (oldText === null) {
      unavailable(file, 'tRPC baseline source is unavailable.');
      return [];
    }
    if (!oldText.includes('export')) return [];
    const newText = context.deleted.has(file) ? '' : read('new', file);
    const dependencies = new Set([file]);
    const unreadable = new Set<string>();
    const readModule = trpcModuleReader(read, exists, { dependencies, unreadable });
    const affected = () => [...dependencies].some((candidate) => changedContractFile(context, candidate));
    if (newText === null) {
      if (!context.changed.has(file)) traceBaselineTrpcModules(oldText, file, readModule);
      if (affected()) unavailable(file, 'tRPC router source is unavailable.');
      return [];
    }
    const compared = compareTrpc(oldText, newText, file, readModule, moved.get(file));
    if (!affected()) return [];
    scanned.add(file);
    incomplete ||= unreadable.size > 0 || compared.incomplete.length > 0;
    for (const reason of new Set([...compared.incomplete, ...unreadable, ...compared.unknown]))
      console.error(terminalSafe(`${file}: ${reason}`));
    return compared.findings.map((finding) => ({ ...finding, file }));
  };
  const findings: (ContractFinding & { file: string })[] = [];
  // Batched base reads: a `git show` per baseline file dominated runs in large tRPC projects.
  const baselineFiles = files.filter((file) => baseline.has(file));
  for (const [file, oldText] of readManyAtBase(context.base, baselineFiles, context.cwd)) {
    read.remember('old', file, oldText);
    findings.push(...routerFindings(file, oldText));
  }
  return { findings, incomplete };
}

function mightUseTrpc(context: ContractContext, read: ReturnType<typeof cacheContractReads>): boolean {
  const candidates = trpcBaselineCandidates(context.base, context.cwd);
  if (!candidates) return true;
  // An excluded path reads as unavailable, which cannot rule tRPC out.
  if (candidates.some(excludedContractPath)) return true;
  for (const [file, source] of readManyAtBase(context.base, candidates, context.cwd)) {
    read.remember('old', file, source);
    if (source === null || hasTrpcInitializerImport(source, file)) return true;
  }
  return false;
}

// `side` says which version the finding's line belongs to; removals point at the base version.
function describe({ side, ...finding }: ContractFinding & { file: string }, ref: string) {
  const where = side === 'old' ? ` (removed; line ${finding.line} is in the version at ${ref})` : '';
  return { ...finding, message: finding.message + where };
}

function checkContracts({
  cwd,
  ref,
  reportRoot = cwd,
  includesFile = () => true,
}: CheckContractsInput): ContractsResult {
  const { base, changed, deleted } = changedSince(ref, cwd);
  const context: ContractContext = {
    cwd,
    base,
    changed,
    deleted,
    includesFile,
    forbidsUnknownInput: false,
    incomplete: false,
  };
  const inScope = (file: string) => !excludedContractPath(file) && includesFile(file);
  const documents = [...changed].filter((file) => inScope(file) && !openApiNames.has(path.posix.basename(file)));
  const projectFiles = changed.size || deleted.size ? new Set(listProjectFiles(cwd)) : new Set<string>();
  const openApi = openApiFindings(context, projectFiles, inScope);
  const files = documents.some((file) => file.endsWith('.ts'))
    ? [...projectFiles].filter((file) => file.endsWith('.ts') && inScope(file) && fs.existsSync(path.join(cwd, file)))
    : [];
  const controllers = files.filter((file) => file.endsWith('.controller.ts'));
  const selected = [...documents, ...[...deleted].filter(inScope)];
  const formatFiles = new Set([...projectFiles, ...deleted]);
  const byFormat = (extension: string) =>
    selected.some((file) => file.endsWith(extension))
      ? [...formatFiles].filter((file) => file.endsWith(extension) && inScope(file))
      : [];
  const comparedFormats = new Set<string>();
  context.forbidsUnknownInput = controllers.length > 0 && projectForbidsUnknownInput(context, files);
  const tsFiles = byFormat('.ts');
  const readTrpc = cacheContractReads((side, file) => readProjectFile(context, side, file));
  const trpcFiles = tsFiles.length && mightUseTrpc(context, readTrpc) ? tsFiles : [];
  const protobufFiles = byFormat('.proto');
  const baseline = trpcFiles.length || protobufFiles.length ? listBaselineFiles(base, cwd) : new Set<string>();
  const trpc = trpcFindings(context, trpcFiles, comparedFormats, { baseline, worktree: projectFiles }, readTrpc);
  const protobuf = protobufFindings(context, protobufFiles, comparedFormats, baseline, projectFiles);
  const findings = [
    ...openApi.findings,
    ...documents.flatMap((file) => documentFindings(context, file)),
    ...controllerFindings(context, controllers),
    ...trpc.findings,
    ...protobuf.findings,
  ];
  const root = findProjectRoot(cwd);
  const located = findings.map((finding) => describe({ ...finding, file: path.join(cwd, finding.file) }, ref));
  const result = assignFindingIds(located, root).map((finding: Finding) => ({
    ...finding,
    file: toPosixPath(path.relative(reportRoot, finding.file ?? '')),
  }));
  for (const file of [...documents, ...controllers]) comparedFormats.delete(file);
  return {
    scannedFiles: documents.length + openApi.compared + controllers.length + comparedFormats.size,
    findings: result,
    ...((openApi.incomplete || trpc.incomplete || protobuf.incomplete || context.incomplete) && { incomplete: true }),
  };
}

function contractScope(
  cwd: string,
  reportRoot: string,
  selectors: string[],
  settings: LoadedSettings,
): (file: string) => boolean {
  if (!selectors.length) return (file) => !settings.isIgnored?.(cwd, file);
  const { packages, withoutConfig } = discoverWorkspaces(cwd, selectors, reportRoot);
  const prefixes = [...packages, ...withoutConfig].map(({ directory }) => {
    const relative = relativePosix(cwd, directory);
    return relative ? relative + '/' : '';
  });
  return (file) =>
    prefixes.some((prefix) => prefix === '' || file.startsWith(prefix)) && !settings.isIgnored?.(cwd, file);
}

function printText(result: ContractsResult) {
  for (const finding of result.findings) {
    const { file, line, column, message } = finding;
    printTerminalLine(`${file}:${line}:${column} ${findingLabel(finding)} ${message}`);
  }
  console.log(`${result.scannedFiles} file(s) compared, ${result.findings.length} breaking change(s).`);
}

// Contract with bin: argv is everything after `contracts`; resolves to the exit code (0, 1 or 2).
async function run(argv: string[]): Promise<number> {
  try {
    const values = parseOptions(argv);
    if (values.help) {
      console.log(usage);
      return 0;
    }
    const cwd = process.cwd();
    const reportRoot = values['report-root'] ?? cwd;
    const settings = loadSettings({ directory: cwd, explicit: values['loadwise-config'], ignore: values.ignore });
    const minImpact = parseMinImpact(values['min-impact']);
    const includesFile = contractScope(cwd, reportRoot, values.workspace, settings);
    const result = checkContracts({ cwd, ref: values['changed-since'], reportRoot, includesFile });
    result.findings = filterMinImpact(
      annotateImpact(settings.apply(result.findings, reportRoot), impactByRule),
      minImpact,
    );
    if (values.json) console.log(JSON.stringify(result, null, 2));
    else {
      printText(result);
      reportTextFindings(result.findings);
      const note = settings.warningNote(result.findings);
      if (note) console.log(note);
    }
    if (result.incomplete) return 2;
    return settings.exitCount(result.findings) ? 1 : 0;
  } catch (error) {
    console.error(terminalSafe(error instanceof Error ? error.message : String(error)));
    return 2;
  }
}

export { run, checkContracts };

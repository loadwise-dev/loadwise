import { AsyncLocalStorage } from 'node:async_hooks';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const pillarNames = { performance: 'perf', reliability: 'rel', security: 'sec', accessibility: 'a11y' };
const projectContext = new AsyncLocalStorage();
const { readdirSync, readFileSync } = fs;
const schemaProjects = new Set(['prisma-shop', 'drizzle-app', 'typeorm-app', 'sequelize-app', 'mongoose-app']);

function snapshot(root, prefix = '') {
  const files = {};
  for (const entry of readdirSync(root, { withFileTypes: true })) {
    const filename = path.join(root, entry.name);
    const key = prefix + entry.name;
    if (entry.isDirectory()) Object.assign(files, snapshot(filename, key + '/'));
    if (entry.isFile()) files[key] = readFileSync(filename, 'utf8');
  }
  return files;
}

// test/performance/index-rules-fixtures.ts overlays sources on five physical schema projects.
export function schemaFiles(projectRoot, files) {
  const selected = new Set();
  for (const filename of Object.keys(files)) {
    const normalized = filename.replaceAll('\\', '/');
    const project = /^\.\.\/fixtures\/schema\/([^/]+)\//.exec(normalized)?.[1];
    if (schemaProjects.has(project)) selected.add(project);
  }
  const result = {};
  for (const project of selected) {
    const folder = path.join(projectRoot, 'test/performance/fixtures/schema', project);
    Object.assign(result, snapshot(folder, `../fixtures/schema/${project}/`));
  }
  return result;
}

// Restrict disk reads to the individual synthetic project inside the worker's private mount.
function fixtureRoot(paths) {
  const roots = new Set();
  for (const filename of paths) {
    if (typeof filename !== 'string') return;
    const relative = path.relative(os.tmpdir(), path.resolve(filename));
    if (!relative || path.isAbsolute(relative) || relative.split(path.sep)[0] === '..') return;
    const parts = relative.split(path.sep);
    const depth = parts[0] === 'AI-Work' ? 2 : 1;
    if (parts.length < depth) return;
    roots.add(path.join(os.tmpdir(), ...parts.slice(0, depth)));
  }
  if (roots.size === 1) return roots.values().next().value;
}

function recordProgram(program, inputs, analyzers) {
  const context = projectContext.getStore();
  if (!context) return;
  const compiler = program.getCompilerOptions();
  for (const filename of inputs) {
    if (!filename.endsWith('.loadwise-script.ts')) continue;
    const source = program.getSourceFile(filename);
    if (source) (context.virtualFiles ??= {})[filename] = source.text;
  }
  const libs = program
    .getSourceFiles()
    .filter((file) => program.isSourceFileDefaultLibrary(file))
    .map((file) => path.basename(file.fileName));
  context.programs.push({
    compiler,
    libs,
    rootNames: program.getRootFileNames(),
    targets: inputs,
    analyzers: analyzers.map((analyzer) => analyzer.pillar),
  });
}

function emitProject(context, expected) {
  const { entry, root, programs, policy, ruleIds, checker, fixOptions } = context;
  const config = { ...context.config, fixOptions };
  const files = snapshot(root);
  const relative = (filename) => path.relative(root, filename).replaceAll('\\', '/');
  const virtualFiles = Object.fromEntries(
    Object.entries(context.virtualFiles ?? {}).map(([name, text]) => [relative(name), text]),
  );
  const targets = programs.flatMap((program) => program.targets.map(relative));
  const rootNames = programs.flatMap((program) => program.rootNames.map(relative));
  const target = targets[0] ?? Object.keys(files).find((name) => /\.(prisma|sql|html|vue|svelte|astro)$/.test(name));
  const record = {
    entry,
    root,
    files,
    rootNames,
    targets,
    target,
    virtualFiles,
    checker: checker ?? pillarNames[programs[0]?.analyzers[0]] ?? 'perf',
    ruleIds,
    compiler: programs[0]?.compiler,
    libs: programs[0]?.libs,
    policy,
    config: { ...config, programs, snapshot: globalThis.__projectCapture.currentSnapshot?.() },
    expected,
  };
  globalThis.__fixture(record);
}

function captureSources(options, run) {
  if (options.policy) options = { ...options, policy: globalThis.__observePolicy(options.policy) };
  const { project, files, standaloneFiles, onlyFiles, policy, analyzers } = options;
  const paths = [project, files, standaloneFiles].flat().filter((value) => value !== undefined);
  const root = fixtureRoot(paths);
  if (!root) throw new Error('analyzeSources outside a single temporary fixture');
  const outer = projectContext.getStore();
  const context = outer ?? { entry: 'analyzeSources', root, programs: [], policy };
  context.config = {
    ...context.config,
    project,
    files,
    standaloneFiles,
    onlyFiles,
    analyzers: analyzers?.map((analyzer) => analyzer.pillar) ?? ['performance'],
  };
  const result = projectContext.run(context, run, options);
  if (!outer) emitProject(context, result.findings);
  return result;
}

function captureSiteFixes(args, run) {
  const context = { entry: 'scanWithFixes', programs: [], config: { comments: false } };
  const result = projectContext.run(context, run, ...args);
  context.root = fixtureRoot([result.root]);
  if (context.root) emitProject(context, result.findings);
  return result;
}

async function captureVerification(request, run) {
  if (request.policy) request = { ...request, policy: globalThis.__observePolicy(request.policy) };
  const { root, ruleId, pillar, policy, migrations } = request;
  if (!fixtureRoot([root]) || !pillarNames[pillar]) throw new Error('unsupported fix verification project');
  const context = {
    entry: 'verifyFix.scanProject',
    root,
    policy,
    programs: [],
    checker: pillarNames[pillar],
    ruleIds: [ruleId],
    config: { migrations, comments: false, phase: root.includes('verification-rescan-') ? 'after' : 'before' },
  };
  const expected = await projectContext.run(context, run, request);
  emitProject(context, expected);
  return expected;
}

function captureSchema(entry, args, run, moduleDirectory) {
  if (projectContext.getStore()) return run(...args);
  const physicalRoot = path.resolve(moduleDirectory, '../../../../test/performance/fixtures/schema');
  const schemaProject = path.relative(physicalRoot, args[0]);
  const root = schemaProjects.has(schemaProject) ? args[0] : fixtureRoot([args[0]]);
  if (!root) throw new Error('schema check outside a known fixture');
  const context = { entry, root, programs: [], config: { options: args[1] } };
  const expected = projectContext.run(context, run, ...args);
  emitProject(context, expected);
  return expected;
}

function noteFixOptions(options) {
  const context = projectContext.getStore();
  if (context) context.fixOptions = JSON.parse(options);
}

globalThis.__insideProject = () => Boolean(projectContext.getStore());
globalThis.__projectCapture = {
  recordProgram,
  captureSources,
  captureSiteFixes,
  captureVerification,
  captureSchema,
  noteFixOptions,
};

export function transformProject(relativePath, source) {
  switch (relativePath) {
    case 'lib/performance/schema/context.js':
      return source + '\nglobalThis.__projectCapture.currentSnapshot = currentSnapshot;\n';
    case 'lib/performance/program-scan.js':
      return source.replace(
        'const optionErrors = program.getOptionsDiagnostics();',
        'globalThis.__projectCapture.recordProgram(program, inputs, analyzers); $&',
      );
    case 'lib/performance/projects.js':
      return source.replace(
        'function analyzeSources(options) {',
        `
                function analyzeSources(options) {
                    return globalThis.__projectCapture.captureSources(options, originalAnalyzeSources);
                }
                function originalAnalyzeSources(options) {`,
      );
    case 'test/performance/site-fix-helpers.js':
      return source.replace(
        'function scanWithFixes(',
        `
                function scanWithFixes(...args) {
                    return globalThis.__projectCapture.captureSiteFixes(args, originalScanWithFixes);
                }
                function originalScanWithFixes(`,
      );
    case 'test/shared/fix-verification.js':
      return source.replace(
        'async function scanProject(request) {',
        `
                function scanProject(request) {
                    return globalThis.__projectCapture.captureVerification(request, originalScanProject);
                }
                async function originalScanProject(request) {`,
      );
    case 'lib/performance/index-rules/redundant-indexes.js':
    case 'lib/performance/schema/prisma-schema.js':
      return source.replace(
        /function (checkRedundantSchemaIndexes|checkSchemaFile)\(/,
        `
                function $1(...args) {
                    return globalThis.__projectCapture.captureSchema('$1', args, originalSchemaCheck, import.meta.dirname);
                }
                function originalSchemaCheck(`,
      );
    default:
      return source;
  }
}

// Records the calls one built test file makes to the source analyzers (performance, reliability, security, accessibility).
// Run by record.mjs with the checkout as working directory, allowed to write only below its own temporary directory.
import { AsyncLocalStorage } from 'node:async_hooks';
import { createRequire, registerHooks } from 'node:module';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { transformProject, schemaFiles } from './project.mjs';
import { transformDirect } from './direct.mjs';
import { transformOther } from './other.mjs';
import { transformMarkup } from './markup.mjs';
import { transformPerfDirect } from './perf-direct.mjs';
import { transformFixes } from './fixes.mjs';
import { allowOnlyGit, diskSnapshot, knownRulesByChecker, markedFolder, neutralTempPaths, treeOf } from './shared.mjs';

const project = process.cwd();
const dist = path.join(project, 'dist');
const ts = createRequire(path.join(project, 'package.json'))('typescript');
const tests = new AsyncLocalStorage();
const programs = new WeakMap();
const overlays = new WeakMap();
const checkers = { performance: 'perf', reliability: 'rel', security: 'sec', accessibility: 'a11y' };
const slash = (name) => name.replaceAll('\\', '/');
const send = (message) =>
  process.stdout.write(
    '@@golden ' +
      neutralTempPaths(JSON.stringify(message), tempRoot)
        .replaceAll('\u2028', '\\u2028')
        .replaceAll('\u2029', '\\u2029') +
      '\n',
  );
let activeProgram;
// The LOADWISE_ variables a test set or changed for the call being recorded.
function changedSettings() {
  const changed = Object.entries(process.env).filter(
    ([name, value]) => name.startsWith('LOADWISE_') && startingSettings[name] !== value,
  );
  return changed.length ? Object.fromEntries(changed.sort()) : undefined;
}
let analyzing = false;
let variant;
let input = '';
for await (const chunk of process.stdin.setEncoding('utf8')) input += chunk;
const { file: testFile, tempRoot } = JSON.parse(input);
process.env.TMP = process.env.TEMP = process.env.TMPDIR = tempRoot;
process.env.LOCALAPPDATA = tempRoot;
process.env.LOADWISE_AGENT = '0';
const startingSettings = { ...process.env };
if (os.tmpdir() !== tempRoot || !process.permission || process.permission.has('fs.write', project))
  throw Error('Expected a worker that can write only to its own temporary directory');
const scratchProject = path.join(tempRoot, 'virtual-project');
globalThis.__scratchProject = scratchProject;
allowOnlyGit();
const rules = await knownRulesByChecker(dist);
const supported = (id) => rules.has(id) && rules.get(id) !== 'maint';
const unique = (values) => [...new Set(values.filter(supported))];
globalThis.__programRoot = (original) => {
  const test = tests.getStore();
  return test?.writes ? scratchProject : original;
};

let nextDirectory = 0;
const makeDirectory = fs.mkdtempSync;
fs.mkdtempSync = (prefix, options) => {
  if (typeof prefix !== 'string' || !path.resolve(prefix).startsWith(tempRoot + path.sep) || options)
    return makeDirectory(prefix, options);
  const name = prefix + String(++nextDirectory).padStart(6, '0');
  fs.mkdirSync(name);
  return name;
};

const observedPolicies = new WeakMap();
globalThis.__observePolicy = (policy) => {
  if (!policy || !Object.values(policy).some((value) => typeof value === 'function')) return policy;
  const observed = { ...policy };
  for (const [key, original] of Object.entries(policy)) {
    if (typeof original !== 'function' || observedPolicies.has(original)) continue;
    const calls = [];
    observed[key] = function (...args) {
      const result = original.apply(this, args);
      calls.push({ args, result, returnedUndefined: result === undefined || undefined });
      return result;
    };
    observedPolicies.set(observed[key], { $function: original.name || key, calls });
  }
  return observed;
};
function serialize(value) {
  return JSON.stringify(value, (key, member) => {
    if (member instanceof Set) return { $set: [...member] };
    if (member instanceof Map) return { $map: [...member] };
    if (member instanceof RegExp) return { $regexp: member.source, flags: member.flags };
    if (typeof member === 'function') return observedPolicies.get(member) ?? { $function: member.name || key };
    if (typeof member === 'bigint') return { $bigint: String(member) };
    if (typeof member === 'number' && !Number.isFinite(member)) return { $number: String(member) };
    return member;
  });
}

globalThis.__remember = (program) => {
  for (const file of program.getSourceFiles()) {
    if (!program.isSourceFileDefaultLibrary(file)) programs.set(file, program);
  }
  return program;
};
globalThis.__overlay = (program, root, overlay, callback, sourceFile) => {
  const files = Object.fromEntries([...overlay].map(([name, text]) => [slash(path.relative(root, name)), text]));
  if (root === scratchProject) {
    for (const name of Object.keys(files)) {
      const prefix = name.match(/^\.\.\/index-coverage-[\w-]+\//)?.[0];
      if (!prefix) continue;
      const disk = treeOf(path.resolve(root, prefix));
      for (const [relative, text] of Object.entries(disk)) files[prefix + relative] ??= text;
    }
  }
  overlays.set(program, { root, files: { ...schemaFiles(project, files), ...files } });
  const previous = activeProgram;
  activeProgram = program;
  try {
    return callback(program, sourceFile);
  } finally {
    activeProgram = previous;
  }
};
function inMemoryPath(filename) {
  return slash(filename).startsWith(slash(tempRoot) + '/');
}
function projectRootOf(filename) {
  const parts = path.relative(tempRoot, path.resolve(filename)).split(path.sep);
  return path.join(tempRoot, ...parts.slice(0, parts[0] === 'AI-Work' ? 2 : 1));
}
function programInput(program, sourceFile) {
  if (!program?.getSourceFiles) {
    if (!sourceFile) return {};
    const beside = inMemoryPath(sourceFile.fileName) ? treeOf(projectRootOf(sourceFile.fileName)) : {};
    const root = projectRootOf(sourceFile.fileName);
    return {
      files: {
        ...Object.fromEntries(Object.entries(beside).map(([name, text]) => [slash(path.join(root, name)), text])),
        [slash(sourceFile.fileName)]: sourceFile.text,
      },
      compiler: {
        target: sourceFile.languageVersion,
        scriptKind: sourceFile.scriptKind,
        parentNodes: Boolean(sourceFile.endOfFileToken?.parent),
      },
    };
  }
  const virtual = overlays.get(program);
  const filename = sourceFile.fileName;
  const inMemory = inMemoryPath(filename);
  const root = virtual?.root ?? (inMemory ? projectRootOf(filename) : path.dirname(filename));
  const relative = (name) => slash(path.relative(root, name));
  const files = { ...(inMemory ? treeOf(root) : {}), ...virtual?.files };
  const libs = [];
  for (const file of program.getSourceFiles()) {
    if (program.isSourceFileDefaultLibrary(file)) libs.push(path.basename(file.fileName));
    else files[relative(file.fileName)] ??= file.text;
  }
  return {
    root,
    files,
    compiler: program.getCompilerOptions(),
    libs,
    diskFiles: inMemory ? {} : diskSnapshot(project, root, files),
    rootNames: program.getRootFileNames().map(relative),
    target: relative(filename),
    scriptKind: sourceFile.scriptKind,
  };
}

// Which rules a call is about. createAnalyzer replays need it to tell registrations apart.
function intentFor(test, record) {
  if (variant) return unique([variant.ruleId]);
  const titled = unique(test.name.match(/[a-z][a-z0-9]*(?:-[a-z0-9]+)+/g) ?? []);
  return titled.length === 1 ? titled : unique(record.ruleIds ?? []);
}
globalThis.__captureFixes = (tool, run, args) => {
  const test = tests.getStore();
  const [findings, ...rest] = args;
  const options = tool === 'maint' ? rest[1] : rest[0];
  if (!test || globalThis.__insideAnalyzer()) {
    if (globalThis.__insideProject()) globalThis.__projectCapture.noteFixOptions(serialize(options ?? {}));
    return run(...args);
  }
  const input = JSON.parse(serialize(findings));
  run(...args);
  const { root, cwd, files } = tool === 'maint' ? maintSources(rest[0]) : sourceSources(findings);
  globalThis.__fixture({
    checker: tool === 'maint' ? 'maint' : 'perf',
    entry: 'attachSiteFixes',
    root,
    cwd,
    files,
    policy: { findings: input, tool },
    config: { fixOptions: JSON.parse(serialize(options ?? {})) },
    expected: JSON.parse(serialize(findings)),
  });
};
function maintSources(root) {
  const folder = path.resolve(root);
  const files = inMemoryPath(folder) ? treeOf(folder) : diskSnapshot(project, folder, {});
  return { root: folder, cwd: folder, files };
}
// The source builders resolve a finding's file against the working directory.
function sourceSources(findings) {
  const files = {};
  for (const name of new Set(findings.map((finding) => finding.file).filter((file) => typeof file === 'string'))) {
    const absolute = path.resolve(name);
    const folder = inMemoryPath(absolute) ? projectRootOf(absolute) : markedFolder(project, absolute);
    if (!folder || !fs.existsSync(folder)) continue;
    const tree = inMemoryPath(absolute) ? treeOf(folder) : diskSnapshot(project, folder, {});
    for (const [relative, text] of Object.entries(tree)) files[slash(path.join(folder, relative))] = text;
  }
  return { cwd: process.cwd(), files };
}
globalThis.__fixture = (record) => {
  const test = tests.getStore();
  if (!test || globalThis.__insideProject()) return;
  if (record.skipReason) {
    test.notes.add(record.skipReason);
    return;
  }
  const { sourceFile, program, expected, ...fields } = record;
  if (!Array.isArray(expected)) throw Error('Missing finding array for ' + record.entry);
  const resolved = program?.getSourceFiles ? program : (programs.get(sourceFile) ?? activeProgram);
  const details = programInput(resolved, sourceFile);
  const intended = intentFor(test, record);
  const fired = unique(expected.map((finding) => finding.ruleId));
  const ruleIds = unique([...intended, ...fired, ...(record.ruleIds ?? [])]);
  if (!test.records) return;
  const fixture = {
    checker: record.checker,
    entry: record.entry,
    compiler: {},
    libs: [],
    policy: {},
    config: {},
    ...fields,
    ...details,
    ruleIds,
    intended,
    fired,
    variant,
    expected,
  };
  fixture.compiler ??= {};
  fixture.libs ??= [];
  fixture.policy ??= {};
  fixture.config ??= {};
  if (program && !program.getSourceFiles)
    fixture.config.programView = program.getToolingSourceFiles ? 'toolingOnly' : 'noSourceList';
  fixture.target ??= Object.keys(fixture.files)[0];
  // A test that changes its working directory gets findings and reasons relative to it.
  if (process.cwd() !== project) fixture.cwd ??= process.cwd();
  const env = changedSettings();
  if (env) fixture.config.env = env;
  test.records.push(serialize(fixture));
};
globalThis.__insideAnalyzer = () => analyzing || globalThis.__insideProject();
globalThis.__analyze = (checker, run, args, modules) => {
  if (globalThis.__insideAnalyzer()) return run(...args);
  if (args[2]) args[2] = globalThis.__observePolicy(args[2]);
  const [program, sourceFile, policy] = args;
  analyzing = true;
  try {
    const expected = run(...args);
    const config = { snapshot: globalThis.__projectCapture.currentSnapshot?.() };
    if (modules) {
      config.checks = modules.map(({ checks }) =>
        Object.fromEntries(
          Object.entries(checks).map(([kind, callbacks]) => [kind, callbacks.map((check) => check.name)]),
        ),
      );
    }
    globalThis.__fixture({
      checker,
      entry: modules ? 'createAnalyzer' : 'analyzeFile',
      program,
      sourceFile,
      policy,
      config,
      expected,
    });
    return expected;
  } finally {
    analyzing = false;
  }
};
globalThis.__variant = (spec, label, run) => {
  variant = { ruleId: spec.rule, label, todo: spec.todo?.[label] };
  try {
    return run();
  } finally {
    variant = undefined;
  }
};
let registration = 0;
globalThis.__register = (register, ...args) => {
  const name = args[0];
  const origin = { file: testFile, name, registration: ++registration };
  if (args[1]?.skip) return register(...args);
  const callback = args.pop();
  const body = callback.toString();
  const test = {
    builtFile: testFile,
    name,
    records: [],
    notes: new Set(),
    writes:
      /writeFileSync|mkdirSync/.test(body) && /(frontend-perf|index-coverage-migrations)\.test\.js$/.test(testFile),
  };
  // A failing assertion says nothing about what the analyzers returned before it, so the records are kept.
  function finish(error) {
    send({
      ...origin,
      reason: error ? String(error.code ?? error.name) : [...test.notes].join(', '),
      records: test.records,
    });
    test.records = [];
  }
  return register(...args, function wrapped(context) {
    return tests.run(test, () => {
      let result;
      try {
        result = callback.call(this, context);
      } catch (error) {
        finish(error);
        throw error;
      }
      if (result?.then)
        return result.then(
          (value) => {
            finish();
            return value;
          },
          (error) => {
            finish(error);
            throw error;
          },
        );
      finish();
      return result;
    });
  });
};
function instrumentTests(file, source) {
  const parsed = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  const offsets = [];
  function visit(node) {
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'test')
      offsets.push(node.getStart());
    ts.forEachChild(node, visit);
  }
  visit(parsed);
  for (let i = offsets.length - 1; i >= 0; i--) {
    const start = offsets[i];
    source = source.slice(0, start) + 'globalThis.__register(test,' + source.slice(start + 5);
  }
  return source;
}
function instrument(file, source) {
  if (
    file === 'test/performance/frontend/frontend-perf.test.js' ||
    file === 'test/performance/index-coverage-migrations.test.js'
  )
    source = source.replaceAll("packagePath('test/performance/virtual-project')", 'globalThis.__scratchProject');
  if (file === 'test/performance/helpers.js')
    source = source.replace("packagePath('test/performance/virtual-project')", 'globalThis.__programRoot($&)');
  if (file === 'test/security/helpers.js')
    source = source.replace(
      'createAnalyzer([probe])(program, sourceFile)',
      'globalThis.__probe(() => createAnalyzer([probe])(program, sourceFile))',
    );
  if (file === 'test/shared/fix-verification.js')
    if (file === 'lib/shared/system/git.js')
      source = source.replace(
        "import { execFile, spawnSync } from 'node:child_process';",
        "import { execFile } from 'node:child_process'; const spawnSync = () => ({status:null, error:Object.assign(new Error('Git unavailable'), {code:'ENOENT'})});",
      );
  if (file === testFile || file === 'test/shared/rule-variants.js') source = instrumentTests(file, source);
  if (file === 'test/shared/rule-variants.js') {
    source = source
      .replace('countOf(spec.run, spec.rule, transformed)', 'globalThis.__variant(spec, label, () => $&)')
      .replace(
        'countOf(spec.run, spec.rule, source)',
        'globalThis.__variant(spec, "baseline " + kind + " " + index, () => $&)',
      )
      .replace(
        'return callback(program, sourceFile);',
        'return globalThis.__overlay(program, root, overlay, callback, sourceFile);',
      );
  }
  if (file === 'test/performance/helpers.js')
    source = source.replace(
      'return callback(program, mainSourceFile);',
      'return globalThis.__overlay(program, root, overlay, callback, mainSourceFile);',
    );
  if (file.startsWith('test/')) {
    source = source.replaceAll(
      /^([ \t]*const \w+ = )ts\.createProgram\(([^;]*?)\);$/gm,
      '$1globalThis.__remember(ts.createProgram($2));',
    );
  }
  const analyzer = /^lib\/(performance|security|reliability|accessibility)\/analyze\.js$/.exec(file);
  if (analyzer) {
    const checker = checkers[analyzer[1]];
    const signature = 'function analyzeFile(program, sourceFile, policy) {';
    if (!source.includes(signature)) throw Error('Analyzer signature drift in ' + file);
    if (checker === 'sec') {
      source = source.replace(
        'return ' + signature,
        'return function analyzeFile(...args) { return globalThis.__analyze("sec", analyzeRaw, args, modules === registeredModules ? undefined : modules); }; function analyzeRaw(program, sourceFile, policy) {',
      );
    } else {
      source = source.replace(
        signature,
        'function analyzeFile(...args) { return globalThis.__analyze("' +
          checker +
          '", analyzeRaw, args); } function analyzeRaw(program, sourceFile, policy) {',
      );
    }
  }
  for (const transform of [
    transformMarkup,
    transformDirect,
    transformOther,
    transformPerfDirect,
    transformProject,
    transformFixes,
  ])
    source = transform(file, source);
  return source;
}
globalThis.__probe = (run) => {
  const previous = analyzing;
  analyzing = true;
  try {
    return run();
  } finally {
    analyzing = previous;
  }
};
registerHooks({
  load(url, context, nextLoad) {
    const loaded = nextLoad(url, context);
    if (!url.startsWith('file:') || loaded.format !== 'module') return loaded;
    const file = slash(path.relative(dist, fileURLToPath(url)));
    if (!/^(lib|test)\//.test(file)) return loaded;
    return { ...loaded, source: instrument(file, Buffer.from(loaded.source).toString()) };
  },
});
try {
  await import(pathToFileURL(path.join(dist, testFile)).href);
} catch (error) {
  send({ file: testFile, loadError: error.code ?? error.name, detail: error.message.split('\n')[0].slice(0, 160) });
}

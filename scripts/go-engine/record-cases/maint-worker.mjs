// Records the calls one built test file makes to the maintainability entry points, at the import boundary of the test.
// Run by record.mjs with the checkout as working directory, allowed to write only below its own temporary directory.
import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { allowOnlyGit, knownRulesByChecker, neutralTempPaths } from './shared.mjs';

const project = process.cwd();

// Entry points. `findings` entries return a Finding[] (expected). `data` entries return something else (result).
// `root`, `source`, `file` and `text` are argument positions: the project folder on disk, the ts.SourceFile, the
// project-relative name the function reports findings under, and the source text.
const entries = {
  'lib/maintainability/scan.js#scan': { name: 'scan', params: ['root', 'policy', 'options'], root: 0, report: true },
  'lib/maintainability/scan-changed.js#scanChangedFiles': {
    name: 'scanChangedFiles',
    params: ['root', 'policy', 'changedFiles', 'options'],
    root: 0,
    report: true,
  },
  'lib/maintainability/analysis/analyze-source.js#analyzeSource': {
    name: 'analyzeSource',
    params: ['root', 'file', 'text', 'resolve', 'options'],
    root: 0,
    file: 1,
    text: 2,
    analyzed: true,
  },
  'lib/maintainability/quality/functions.js#analyzeFunctions': {
    name: 'analyzeFunctions',
    params: ['sourceFile', 'relativePath', 'limits'],
    source: 0,
    findings: true,
  },
  'lib/maintainability/quality/size-limits.js#checkSizeLimits': {
    name: 'checkSizeLimits',
    params: ['sourceFile', 'file', 'limits', 'isGenerated'],
    source: 0,
    findings: true,
  },
  'lib/maintainability/quality/type-safety-hygiene.js#checkTypeSafetyHygiene': {
    name: 'checkTypeSafetyHygiene',
    params: ['sourceFile', 'file'],
    source: 0,
    findings: true,
  },
  'lib/maintainability/quality/stray-console.js#checkStrayConsole': {
    name: 'checkStrayConsole',
    params: ['sourceFile', 'file', 'options', 'allowedMethods', 'scanResolver'],
    source: 0,
    findings: true,
  },
  'lib/maintainability/quality/modern-syntax.js#checkModernSyntax': {
    name: 'checkModernSyntax',
    params: ['sourceFile', 'file', 'resolve'],
    source: 0,
    findings: true,
  },
  'lib/maintainability/quality/deprecated-apis.js#checkDeprecatedApis': {
    name: 'checkDeprecatedApis',
    params: ['sourceFile', 'file'],
    source: 0,
    findings: true,
  },
  'lib/maintainability/unused/unused-bindings.js#checkUnusedBindings': {
    name: 'checkUnusedBindings',
    params: ['sourceFile', 'file', 'options'],
    source: 0,
    findings: true,
  },
  'lib/maintainability/architecture/data-access.js#checkDataAccess': {
    name: 'checkDataAccess',
    params: ['sourceFile', 'file', 'resolve', 'policy', 'compilerOptions'],
    source: 0,
    findings: true,
  },
  'lib/maintainability/architecture/data-access.js#validateDataAccess': {
    name: 'validateDataAccess',
    params: ['raw', 'toRelative'],
    data: true,
  },
  'lib/maintainability/architecture/architecture.js#collectEdges': {
    name: 'collectEdges',
    params: ['sourceFile', 'file', 'resolve', 'compilerOptions'],
    source: 0,
    data: true,
  },
  'lib/maintainability/architecture/architecture.js#analyzeArchitecture': {
    name: 'analyzeArchitecture',
    params: ['input'],
    architecture: true,
    findings: true,
  },
  'lib/maintainability/architecture/architecture.js#checkGraph': {
    name: 'checkGraph',
    params: ['input'],
    findings: true,
  },
  'lib/maintainability/architecture/graph.js#checkGraph': { name: 'checkGraph', params: ['input'], findings: true },
  'lib/maintainability/architecture/layout.js#checkPlacement': {
    name: 'checkPlacement',
    params: ['files', 'rules'],
    findings: true,
  },
  'lib/maintainability/quality/tsconfig-strict.js#checkTsconfigStrictness': {
    name: 'checkTsconfigStrictness',
    params: ['root', 'inventory'],
    root: 0,
    findings: true,
  },
  'lib/maintainability/unused/verified-private-types.js#attachVerifiedPrivateTypes': {
    name: 'attachVerifiedPrivateTypes',
    params: ['findings', 'directory'],
    root: 1,
    findings: true,
  },
  'lib/maintainability/cli/inputs.js#listFiles': {
    name: 'listFiles',
    params: ['root', 'exclude', 'isIgnored', 'gitEntries', 'coverage'],
    root: 0,
    data: true,
    after: [4],
  },
  'lib/maintainability/cli/inputs.js#createResolver': {
    name: 'createResolver',
    params: ['root', 'fileSet', 'declarationFiles'],
    root: 0,
    resolver: true,
  },
  'lib/maintainability/quality/duplicates.js#extractImplementations': {
    name: 'extractImplementations',
    params: ['file', 'relativePath', 'isGenerated', 'minimumBodyNodes'],
    source: 0,
    data: true,
  },
  // A stateful index: the golden lists every add and every findings() answer in call order (policy.operations).
  'lib/maintainability/quality/duplicates.js#createDuplicateIndex': {
    name: 'createDuplicateIndex',
    params: [],
    index: true,
    findings: true,
  },
};

const slash = (name) => name.replaceAll('\\', '/');
const unique = (values) => [...new Set(values)];

await worker();

// ---------------------------------------------------------------- worker

async function worker() {
  const { AsyncLocalStorage } = await import('node:async_hooks');
  const { registerHooks } = await import('node:module');
  const os = await import('node:os');
  const requireFromProject = createRequire(path.join(project, 'package.json'));
  const ts = requireFromProject('typescript');
  const dist = path.join(process.cwd(), 'dist');
  const tests = new AsyncLocalStorage();
  const programs = new WeakMap();
  const resolvers = new WeakMap();
  const observed = new WeakMap();
  const recordsById = new Map();
  let nextId = 0;
  const send = (message) =>
    process.stdout.write(
      '@@maint ' + JSON.stringify(message).replaceAll('\u2028', '\\u2028').replaceAll('\u2029', '\\u2029') + '\n',
    );
  let input = '';
  for await (const chunk of process.stdin.setEncoding('utf8')) input += chunk;
  const { file: testFile, tempRoot } = JSON.parse(input);
  process.env.TMP = process.env.TEMP = process.env.TMPDIR = tempRoot;
  process.env.LOCALAPPDATA = tempRoot;
  process.env.LOADWISE_AGENT = '0';
  if (os.tmpdir() !== tempRoot || !process.permission || process.permission.has('fs.write', process.cwd()))
    throw Error('Expected a worker that can write only to its own temporary directory');
  allowOnlyGit();
  const known = new Set(
    [...(await knownRulesByChecker(dist))].filter(([, checker]) => checker === 'maint').map(([id]) => id),
  );
  const isTemporary = (name) =>
    typeof name === 'string' && path.isAbsolute(name) && path.resolve(name).startsWith(tempRoot + path.sep);

  let directoryNumber = 0;
  const makeDirectory = fs.mkdtempSync;
  fs.mkdtempSync = (prefix, options) => {
    if (typeof prefix !== 'string' || !path.resolve(prefix).startsWith(tempRoot + path.sep) || options)
      return makeDirectory(prefix, options);
    const name = prefix + String(++directoryNumber).padStart(6, '0');
    fs.mkdirSync(name);
    return name;
  };

  // ---- paths and snapshots
  function baseOf(name) {
    const parts = path.relative(tempRoot, path.resolve(name)).split(path.sep);
    return path.join(tempRoot, ...parts.slice(0, parts[0] === 'AI-Work' ? 2 : 1));
  }
  function readTree(base, directory = base, tree = { files: {}, emptyDirectories: [], links: [] }) {
    const listed = fs
      .readdirSync(directory, { withFileTypes: true })
      .sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
    if (!listed.length && directory !== base) tree.emptyDirectories.push(slash(path.relative(base, directory)));
    for (const entry of listed) {
      const name = path.join(directory, entry.name);
      if (entry.isSymbolicLink()) tree.links.push(slash(path.relative(base, name)));
      else if (entry.isDirectory()) readTree(base, name, tree);
      else if (entry.isFile()) tree.files[slash(path.relative(base, name))] = fs.readFileSync(name, 'utf8');
    }
    return tree;
  }
  const relativeTo = (base, name) => slash(path.relative(base, path.resolve(name))) || '.';

  // ---- values as data
  function replacer(key, member) {
    if (member instanceof Set) return { $set: [...member] };
    if (member instanceof Map) return { $map: [...member] };
    if (member instanceof RegExp) return { $regexp: member.source, flags: member.flags };
    if (typeof member === 'function') {
      const record = observed.get(member);
      if (!record) return { $function: member.name || key };
      recordsById.set(record.id, record);
      return { $function: record.name, $ref: record.id };
    }
    if (typeof member === 'bigint') return { $bigint: String(member) };
    if (typeof member === 'number' && !Number.isFinite(member)) return { $number: String(member) };
    if (member instanceof Error) return { $error: member.name, message: member.message, code: member.code };
    if (member && typeof member === 'object' && typeof member.getSourceFile === 'function' && 'kind' in member)
      return { $node: ts.SyntaxKind[member.kind], text: member.getText?.().slice(0, 200) };
    return member;
  }
  function plain(value) {
    let encoded;
    try {
      encoded = JSON.stringify(value, replacer);
    } catch (error) {
      return { $unserializable: String(error.message).slice(0, 80) };
    }
    return encoded === undefined ? undefined : JSON.parse(encoded);
  }
  // Wraps a function in a recording proxy. Calls to it, and to its function-valued members (a module resolver has
  // some), are kept in the record and written out when the test ends.
  function observe(value, depth = 0) {
    if (typeof value === 'function') {
      if (observed.has(value)) return value;
      const record = { id: ++nextId, name: value.name || 'anonymous', calls: [], resolver: resolvers.get(value) };
      // Callbacks passed in (a resolver's onUnscannedTarget) are observed too, so their calls are part of the table.
      const run = (entry, args, call) => {
        const passed = args.map((argument) => (typeof argument === 'function' ? observe(argument) : argument));
        entry.args = plain(passed);
        record.calls.push(entry);
        try {
          const result = call(passed);
          entry.result = plain(result);
          return result;
        } catch (error) {
          entry.threw = error.message;
          throw error;
        }
      };
      const proxy = new Proxy(value, {
        apply: (target, thisArgument, args) => run({}, args, (passed) => Reflect.apply(target, thisArgument, passed)),
        get(target, property, receiver) {
          const member = Reflect.get(target, property, receiver);
          if (typeof member !== 'function' || typeof property !== 'string' || property === 'prototype') return member;
          return (...args) => run({ method: property }, args, (passed) => member.apply(target, passed));
        },
      });
      observed.set(proxy, record);
      return proxy;
    }
    if (depth > 4 || !value || typeof value !== 'object' || !hasFunction(value, depth)) return value;
    if (Array.isArray(value)) return value.map((member) => observe(member, depth + 1));
    return Object.fromEntries(Object.entries(value).map(([key, member]) => [key, observe(member, depth + 1)]));
  }
  function hasFunction(value, depth) {
    if (typeof value === 'function') return true;
    if (depth > 4 || !value || typeof value !== 'object') return false;
    if (Array.isArray(value)) return value.some((member) => hasFunction(member, depth + 1));
    const prototype = Object.getPrototypeOf(value);
    if (prototype !== Object.prototype && prototype !== null) return false;
    return Object.values(value).some((member) => hasFunction(member, depth + 1));
  }
  // Replace the placeholders of observed functions with their recorded calls.
  function resolveRefs(value) {
    if (Array.isArray(value)) return value.map(resolveRefs);
    if (!value || typeof value !== 'object') return value;
    if (Object.hasOwn(value, '$ref')) {
      const record = recordsById.get(value.$ref);
      return {
        $function: value.$function,
        ...(record?.resolver ? { $resolver: record.resolver } : {}),
        calls: (record?.calls ?? []).map(resolveRefs),
      };
    }
    return Object.fromEntries(Object.entries(value).map(([key, member]) => [key, resolveRefs(member)]));
  }

  // ---- one recorded call
  function begin(key, spec, args) {
    const call = [...args];
    const config = {};
    const policy = {};
    let files = {};
    let root;
    let target;
    let scriptKind;
    let compiler = {};
    let base;
    let skip;
    const rootValue = spec.root === undefined ? undefined : args[spec.root];
    const addTree = () => {
      const tree = readTree(base);
      files = tree.files;
      if (tree.emptyDirectories.length) config.emptyDirectories = tree.emptyDirectories;
      if (tree.links.length) config.links = tree.links;
    };
    if (spec.root !== undefined) {
      if (isTemporary(rootValue)) {
        base = baseOf(rootValue);
        root = relativeTo(base, rootValue);
        addTree();
      } else skip = 'the project folder is outside the temporary test folder: ' + String(rootValue).slice(0, 80);
    }
    if (spec.source !== undefined) {
      const sourceFile = args[spec.source];
      const fileName = sourceFile.fileName;
      compiler = {
        target: sourceFile.languageVersion,
        scriptKind: sourceFile.scriptKind,
        parentNodes: Boolean(sourceFile.endOfFileToken?.parent),
      };
      scriptKind = sourceFile.scriptKind;
      if (isTemporary(fileName)) {
        base = baseOf(fileName);
        addTree();
        target = relativeTo(base, fileName);
        root = '.';
      } else target = slash(fileName);
      files[target] = sourceFile.text;
      const program = programs.get(sourceFile);
      if (program) {
        const nameOf = (name) => (base && isTemporary(name) ? relativeTo(base, name) : slash(name));
        config.program = {
          rootNames: program.getRootFileNames().map(nameOf),
          compilerOptions: plain(program.getCompilerOptions()),
        };
        for (const other of program.getSourceFiles()) {
          if (!program.isSourceFileDefaultLibrary(other)) files[nameOf(other.fileName)] ??= other.text;
        }
      }
    }
    if (spec.text !== undefined && typeof args[spec.text] === 'string') {
      target = slash(path.posix.join(root === '.' || root === undefined ? '' : root, args[spec.file]));
      files[target] = args[spec.text];
    }
    if (spec.architecture) {
      const [input] = args;
      const described = [];
      for (const entry of input.files) {
        const fileName = entry.sourceFile.fileName;
        if (isTemporary(fileName) && !base) {
          base = baseOf(fileName);
          addTree();
        }
        const name = isTemporary(fileName) ? relativeTo(base, fileName) : slash(fileName);
        files[name] = entry.sourceFile.text;
        described.push({ file: entry.file, fileName: name, compilerOptions: entry.compilerOptions });
      }
      target = described[0]?.fileName;
      const resolve = observe(input.resolve);
      call[0] = { ...input, resolve };
      Object.assign(policy, { files: described, resolve, boundaries: input.boundaries });
    } else {
      spec.params.forEach((name, position) => {
        if (position === spec.source || position === spec.root || position === spec.text) return;
        call[position] = observe(args[position]);
        policy[name] = call[position];
      });
    }
    const encoded = JSON.stringify(policy, replacer);
    return {
      key,
      spec,
      config,
      root,
      target,
      scriptKind,
      compiler,
      base,
      skip,
      call,
      args,
      files: Object.fromEntries(Object.entries(files).sort(([a], [b]) => (a < b ? -1 : 1))),
      policy: encoded === undefined ? {} : JSON.parse(encoded),
    };
  }
  function finishCall(context, result, error) {
    const { spec } = context;
    if (error) {
      context.thrown = { name: error.name, code: error.code, message: error.message };
      return;
    }
    let expected = [];
    let rest;
    if (spec.report || spec.analyzed) {
      const { findings, ...others } = result;
      expected = Array.isArray(findings) ? findings : [];
      rest = others;
    } else if (spec.findings) expected = result;
    else if (!spec.resolver) rest = result;
    context.expected = plain(expected) ?? [];
    context.rest = rest === undefined ? undefined : plain(rest);
    if (spec.after) context.after = spec.after.map((position) => plain(context.args[position]));
  }
  function finalize(context, test) {
    const { spec } = context;
    if (spec.index) indexFixture(context);
    const expected = resolveRefs(context.expected ?? []);
    const fixture = {
      checker: 'maint',
      entry: spec.name,
      kind: spec.data || spec.resolver ? 'data' : 'findings',
      compiler: context.compiler,
      libs: [],
      policy: resolveRefs(context.policy),
      config: context.config,
      ...(context.root === undefined ? {} : { root: context.root }),
      files: context.files,
      ...(context.target === undefined ? {} : { target: context.target }),
      ...(context.scriptKind === undefined ? {} : { scriptKind: context.scriptKind }),
    };
    if (context.thrown) fixture.config = { ...fixture.config, threw: context.thrown };
    if (spec.resolver) fixture.result = { calls: resolveRefs(observed.get(context.proxy)?.calls ?? []) };
    else if (context.rest !== undefined) fixture.result = resolveRefs(context.rest);
    if (context.after) fixture.result = { value: fixture.result, after: resolveRefs(context.after) };
    const fired = unique((context.reported ?? expected).map((finding) => finding.ruleId).filter((id) => known.has(id)));
    const titled = unique(test.name.match(/[a-z][a-z0-9]*(?:-[a-z0-9]+)+/g) ?? []).filter((id) => known.has(id));
    Object.assign(fixture, { ruleIds: unique([...titled, ...fired]), intended: titled, fired, expected });
    let encoded = JSON.stringify(fixture);
    const spellings = (path) =>
      unique([path, slash(path), path.replaceAll('\\', '\\\\')]).sort((a, b) => b.length - a.length);
    if (context.base) for (const variant of spellings(context.base)) encoded = encoded.replaceAll(variant, '<root>');
    encoded = neutralTempPaths(encoded, tempRoot, '<vfs>');
    if (/-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----[\\nr\s]+[a-zA-Z0-9+/]{80}/.test(encoded))
      throw Error('Private key data excluded');
    return encoded;
  }

  globalThis.__maintObserve = (key, raw) => {
    const spec = entries[key];
    return function observedEntry(...args) {
      const test = tests.getStore();
      if (!test) return raw.apply(this, args);
      if (spec.index) return recordIndex(test, key, spec, raw.apply(this, args));
      const context = begin(key, spec, args);
      if (context.skip) {
        test.notes.add(context.skip);
        return raw.apply(this, args);
      }
      test.records.push(context);
      let result;
      try {
        result = raw.apply(this, context.call);
      } catch (error) {
        finishCall(context, undefined, error);
        throw error;
      }
      if (result && typeof result.then === 'function') {
        return result.then(
          (value) => {
            finishCall(context, value);
            return value;
          },
          (error) => {
            finishCall(context, undefined, error);
            throw error;
          },
        );
      }
      finishCall(context, result);
      if (spec.resolver) {
        resolvers.set(result, { root: context.root, fileSet: [...(args[1] ?? [])], declarationFiles: args[2] ?? [] });
        context.proxy = observe(result);
        return context.proxy;
      }
      return result;
    };
  };
  // The index keeps state between calls, so the record is its whole call sequence. The inner `add` calls the inner
  // `addExtracted`, which is therefore not recorded twice. Each add keeps its own text: a file can be added twice.
  function recordIndex(test, key, spec, index) {
    const operations = [];
    test.records.push({ key, spec, operations, config: {}, compiler: {}, policy: {}, files: {} });
    return {
      ...index,
      addExtracted(relativePath, extracted) {
        operations.push({ method: 'addExtracted', args: plain([relativePath, extracted]) });
        return index.addExtracted(relativePath, extracted);
      },
      add(sourceFile, relativePath) {
        operations.push({
          method: 'add',
          fileName: slash(sourceFile.fileName),
          relativePath,
          text: sourceFile.text,
          compiler: {
            target: sourceFile.languageVersion,
            scriptKind: sourceFile.scriptKind,
            parentNodes: Boolean(sourceFile.endOfFileToken?.parent),
          },
        });
        return index.add(sourceFile, relativePath);
      },
      findings() {
        const result = index.findings();
        operations.push({ method: 'findings', result: plain(result) });
        return result;
      },
    };
  }
  function indexFixture(context) {
    const added = context.operations.filter((operation) => operation.method === 'add');
    const answers = context.operations
      .filter((operation) => operation.method === 'findings')
      .map((operation) => operation.result);
    const files = {};
    for (const operation of added) files[operation.fileName] ??= operation.text;
    Object.assign(context, {
      policy: { operations: context.operations },
      compiler: added[0]?.compiler ?? {},
      target: added[0]?.fileName,
      files: Object.fromEntries(Object.entries(files).sort(([a], [b]) => (a < b ? -1 : 1))),
      expected: answers.at(-1) ?? [],
      reported: answers.flat(),
    });
  }

  globalThis.__remember = (program) => {
    for (const file of program.getSourceFiles())
      if (!program.isSourceFileDefaultLibrary(file)) programs.set(file, program);
    return program;
  };

  let registration = 0;
  globalThis.__register = (registerTest, ...args) => {
    const name = args[0];
    const origin = { file: testFile, name, registration: ++registration };
    if (args[1]?.skip) return registerTest(...args);
    const callback = args.pop();
    const test = { name, records: [], notes: new Set() };
    // A failing assertion says nothing about what the entry points returned before it, so the records are kept.
    function finish(error) {
      let records = [];
      try {
        records = test.records.map((context) => finalize(context, test));
      } catch (failure) {
        send({ ...origin, reason: 'capture failed: ' + failure.message.slice(0, 160), records: [] });
        return;
      }
      send({ ...origin, reason: error ? String(error.code ?? error.name) : [...test.notes].join(', '), records });
      test.records.length = 0;
    }
    return registerTest(...args, function wrapped(context) {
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

  function instrument(file, source) {
    if (file === 'lib/shared/system/git.js')
      return source.replace(
        "import { execFile, spawnSync } from 'node:child_process';",
        "import { execFile } from 'node:child_process'; const spawnSync = () => ({status:null, error:Object.assign(new Error('Git unavailable'), {code:'ENOENT'})});",
      );
    if (!file.startsWith('test/')) return source;
    const parsed = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
    const edits = [];
    if (file === testFile)
      (function visit(node) {
        if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'test')
          edits.push({ start: node.getStart(), end: node.getStart() + 5, text: 'globalThis.__register(test,' });
        ts.forEachChild(node, visit);
      })(parsed);
    for (const statement of parsed.statements) {
      const bindings = ts.isImportDeclaration(statement) ? statement.importClause?.namedBindings : undefined;
      if (!bindings || !ts.isNamedImports(bindings)) continue;
      const module = path.posix.normalize(path.posix.join(path.posix.dirname(file), statement.moduleSpecifier.text));
      const wrapped = [];
      const specifiers = bindings.elements.map((part) => {
        const imported = (part.propertyName ?? part.name).text;
        if (!Object.hasOwn(entries, module + '#' + imported)) return part.getText();
        wrapped.push({ local: part.name.text, key: module + '#' + imported });
        return imported + ' as __raw_' + part.name.text;
      });
      if (!wrapped.length) continue;
      const newlines = statement.getText().split('\n').length - 1;
      const helpers = wrapped
        .map(
          ({ local, key }) =>
            'const ' + local + ' = globalThis.__maintObserve(' + JSON.stringify(key) + ', __raw_' + local + ');',
        )
        .join('');
      edits.push({
        start: statement.getStart(),
        end: statement.end,
        text:
          'import { ' +
          specifiers.join(', ') +
          ' } from ' +
          JSON.stringify(statement.moduleSpecifier.text) +
          ';' +
          helpers +
          '\n'.repeat(newlines),
      });
    }
    edits.sort((a, b) => b.start - a.start);
    for (const edit of edits) source = source.slice(0, edit.start) + edit.text + source.slice(edit.end);
    return source.replaceAll(
      /^([ \t]*const \w+ = )ts\.createProgram\(([^;]*?)\);$/gm,
      '$1globalThis.__remember(ts.createProgram($2));',
    );
  }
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
    send({
      file: testFile,
      loadError: error.code ?? error.name,
      detail: String(error.message).split('\n')[0].slice(0, 160),
    });
  }
}

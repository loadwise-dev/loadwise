// These entry points take text, structured data or annotated migration units.
// Capture the result before the test's filters and assertions run.
const securityFiles = {
  'azure-pipelines': 'checkAzurePipelines',
  'bitbucket-pipelines': 'checkBitbucketPipelines',
  circleci: 'checkCircleci',
  compose: 'checkCompose',
  dockerfile: 'checkDockerfile',
  'github-actions': 'checkGithubActions',
  'gitlab-ci': 'checkGitlabCi',
  'hosting-config': 'checkHostingConfig',
  jenkinsfile: 'checkJenkinsfile',
  kubernetes: 'checkKubernetes',
  nginx: 'checkWebServerConfig',
  'package-scripts': 'checkPackageScripts',
  secrets: 'checkSecrets',
  terraform: 'checkTerraform',
};

const entries = new Map([
  ...Object.entries(securityFiles).map(([name, entry]) => [`lib/security/files/${name}.js`, [entry]]),
  ['lib/performance/migrations/extract-code.js', ['extractCodeFile']],
  ['lib/performance/migrations/extract-sql.js', ['extractSqlText']],
  ['lib/performance/migrations/operations.js', ['annotateUnit']],
  ['lib/performance/migrations/rules-mysql.js', ['checkMysqlUnit']],
  ['lib/performance/migrations/rules-postgres.js', ['checkPostgresUnit']],
  ['lib/performance/migrations/rules-sqlite.js', ['checkSqliteUnit']],
  ['lib/performance/migrations/sqlserver.js', ['checkSqlServerUnit']],
  ['lib/performance/contracts/graphql.js', ['compareGraphql']],
  ['lib/performance/contracts/openapi.js', ['compareOpenApi']],
  ['lib/performance/contracts/protobuf.js', ['compareProtobuf']],
  ['lib/performance/contracts/dto.js', ['compareDto']],
  ['lib/performance/contracts/trpc.js', ['compareTrpc']],
  ['lib/performance/db/checks.js', ['postgresCatalogFindings', 'mysqlCatalogFindings']],
  ['lib/performance/db/plan-estimates.js', ['planFinding']],
  ['lib/performance/evidence/plans.js', ['inspectPlan']],
  ['lib/performance/evidence/traces.js', ['inspectTraces']],
]);

const syntheticNames = {
  checkCompose: 'compose.yml',
  checkJenkinsfile: 'Jenkinsfile',
  checkKubernetes: 'workload.yaml',
  checkWebServerConfig: 'nginx.conf',
  checkTerraform: 'main.tf',
};

const singleRules = {
  checkAzurePipelines: 'azure-pipelines-script-injection',
  checkCompose: 'compose-hardcoded-secret',
  checkKubernetes: 'kubernetes-privileged-container',
  checkSecrets: 'committed-secret',
  checkSqlServerUnit: 'migration-sqlserver-offline-index',
};

function jsonInput(value) {
  return JSON.stringify(value, (key, item) => {
    if (item instanceof Map) return { $map: [...item] };
    if (item instanceof Set) return { $set: [...item] };
    if (typeof item === 'bigint') return { $bigint: String(item) };
    if (typeof item === 'number' && !Number.isFinite(item)) return { $number: String(item) };
    return item;
  });
}

function securityInput(entry, args) {
  const textFirst = Object.hasOwn(syntheticNames, entry);
  const file = textFirst ? args[1] : args[0];
  const target = file ?? syntheticNames[entry];
  const policy = { fileArgument: file ?? null };
  if (entry === 'checkDockerfile') policy.lockfileBeside = args[2];
  if (entry === 'checkGithubActions') policy.repository = JSON.parse(jsonInput(args[2]));
  if (entry === 'checkSecrets') policy.samplePath = args[2] ?? file;
  return { checker: 'sec', target, files: { [target]: textFirst ? args[0] : args[1] }, policy };
}

// Extraction and annotation pass the same operations array into the rule.
const origins = new WeakMap();

// The Mongo tests use a fake gateway. Preserve the ordered command/reply
// transcript so replay needs neither a database nor the test's closures.
globalThis.__observeMongo = async (inspect, gateway, options) => {
  const transcript = [];
  const observed = { ...gateway };
  for (const method of ['command', 'cursor']) {
    observed[method] = async (...args) => {
      const response = await gateway[method](...args);
      transcript.push({ method, args, response });
      return response;
    };
  }
  const result = await inspect(observed, options);
  const target = 'mongo.json';
  const text = JSON.stringify({ databaseName: gateway.databaseName, transcript }, function (key, value) {
    return this[key] instanceof Date ? { $date: value } : value;
  });
  globalThis.__fixture({
    entry: 'inspectMongo',
    checker: 'perf',
    target,
    files: { [target]: text },
    policy: options,
    expected: result.findings,
  });
  return result;
};

function rememberMigration(entry, args, result, compiler) {
  if (entry === 'annotateUnit') {
    const origin = origins.get(args[0]);
    if (origin) origin.policy.annotation = args[1];
    return;
  }
  const [text, { file, dialect }] = args;
  const units = entry === 'extractCodeFile' ? result.units : [result];
  // The extracted operations, before annotateUnit and the rules mutate them, so a replay can start from them
  // instead of re-running the extractor. PostgreSQL defaults keep their libpg-query parse trees.
  units.forEach(({ operations }, unitIndex) => {
    origins.set(operations, {
      target: file,
      files: { [file]: text },
      compiler,
      policy: { extraction: entry, dialect, unitIndex, operations: JSON.parse(jsonInput(operations)) },
    });
  });
}

function migrationInput([unit, registry]) {
  const origin = origins.get(unit.operations);
  if (!origin) return;
  // The PostgreSQL rule mutates this registry across consecutive units.
  const policy = { ...origin.policy, framework: unit.framework, unitDialect: unit.dialect };
  if (registry) policy.registry = JSON.parse(jsonInput(registry));
  return { ...origin, checker: 'rel', policy };
}

function contractInput(entry, args) {
  const [previous, current, identifier, roles, options] = args;
  const policy = { reads: [] };
  let file = identifier;
  if (entry === 'compareGraphql') file = 'schema.graphql';
  if (entry === 'compareOpenApi') file = identifier?.entryFile ?? 'openapi.json';
  if (entry === 'compareDto') {
    file = options.file;
    policy.className = identifier;
    policy.roles = [...roles];
    policy.forbidsUnknownInput = options.forbidsUnknownInput;
  }
  const files = { [`old/${file}`]: previous, [`new/${file}`]: current };
  function observe(read) {
    return (...parameters) => {
      const value = read(...parameters);
      const [side, path] = parameters;
      const text = typeof value === 'string' ? value : value?.text;
      const key = text == null ? null : `${side}/${value?.file ?? path}`;
      if (key) files[key] = text;
      policy.reads.push({ parameters, key });
      return value;
    };
  }
  if (entry === 'compareOpenApi' && identifier) {
    policy.entryFile = identifier.entryFile;
    if (identifier.readDocument) args[2] = { ...identifier, readDocument: observe(identifier.readDocument) };
    // The callback decides after every read whether located findings are returned; replay needs its answer.
    if (identifier.reportFindings) {
      args[2] = {
        ...args[2],
        reportFindings: () => {
          const answer = identifier.reportFindings();
          (policy.reportFindings ??= []).push(answer);
          return answer;
        },
      };
    }
  }
  if (entry === 'compareDto' && options.readModule) args[4] = { ...options, readModule: observe(options.readModule) };
  if (entry === 'compareTrpc' || entry === 'compareProtobuf') {
    args[3] = observe(args[3]);
    if (options) policy.moves = JSON.parse(jsonInput(options));
  }
  return { checker: 'rel', files, target: `new/${file}`, policy };
}

function structuredInput(entry, [document, policy = {}]) {
  const target = `${entry}.json`;
  return { checker: 'perf', target, files: { [target]: jsonInput(document) }, policy };
}

globalThis.__otherFixtureCall = (entry, original, args, compiler = {}) => {
  if (globalThis.__insideAnalyzer()) return original(...args);
  if (entry.startsWith('extract') || entry === 'annotateUnit') {
    const result = original(...args);
    rememberMigration(entry, args, result, compiler);
    return result;
  }
  let input;
  if (entry.startsWith('compare')) input = contractInput(entry, args);
  else if (entry.endsWith('Unit')) input = migrationInput(args);
  else if (entry.startsWith('check')) input = securityInput(entry, args);
  else input = structuredInput(entry, args);
  const result = original(...args);
  const expected = entry === 'planFinding' ? [result] : (result.findings ?? result);
  if (input) {
    const ruleIds = singleRules[entry] ? [singleRules[entry]] : [];
    globalThis.__fixture({ compiler, ...input, entry, expected, ruleIds });
  } else globalThis.__fixture({ skipReason: 'Migration operation list has no captured source' });
  return result;
};

export function transformOther(relativePath, source) {
  if (relativePath === 'test/performance/db-mongo.test.js')
    return source.replaceAll(
      'inspectMongo(createMongoGateway(adapter),',
      'globalThis.__observeMongo(inspectMongo, createMongoGateway(adapter),',
    );
  if (relativePath === 'lib/reliability/standalone-sources.js')
    return source.replace('function checkStandaloneFile(absolute, skippedFiles) {', standaloneWrapper());
  for (const entry of entries.get(relativePath) ?? []) {
    const declaration = new RegExp(`^(export )?function ${entry}\\(`, 'm');
    const match = source.match(declaration);
    if (!match) throw new Error(`Missing ${entry} in ${relativePath}`);
    const effectiveDefault =
      {
        checkDockerfile: 'if (args[2] === undefined) args[2] = hasLockfileBeside(args[0])',
        checkGithubActions: 'if (args[2] === undefined) args[2] = unknownRepository',
        checkPostgresUnit: 'if (args[1] === undefined) args[1] = createPostgresRegistry()',
      }[entry] ?? '';
    const syntaxOptions =
      {
        extractCodeFile:
          ', { target: ts.ScriptTarget.Latest, scriptKind: scriptKindFor(args[1].file), parentNodes: true }',
        compareDto: ', { target: ts.ScriptTarget.Latest, scriptKind: ts.ScriptKind.TS, parentNodes: true }',
        compareTrpc: ', { target: ts.ScriptTarget.Latest, parentNodes: true }',
      }[entry] ?? '';
    source = source.replace(declaration, `function fixtureOriginal_${entry}(`);
    source += `\n${match[1] ?? ''}function ${entry}(...args) {
      ${effectiveDefault}
      return globalThis.__otherFixtureCall('${entry}', fixtureOriginal_${entry}, args${syntaxOptions})
    }\n`;
  }
  return source;
}

function standaloneWrapper() {
  return `function checkStandaloneFile(absolute, skippedFiles) {
    const skipped = skippedFiles.length;
    const expected = originalStandalone(absolute, skippedFiles);
    if (skippedFiles.length === skipped && !globalThis.__insideAnalyzer()) {
      globalThis.__fixture({ entry: 'checkStandaloneFile', checker: 'rel', target: absolute,
        files: { [absolute]: readBoundedSourceBytes(absolute, 'Standalone', compactInlineImages).toString('utf8') },
        compiler: { target: bundled.ScriptTarget.Latest, parentNodes: true },
        ruleIds: ['swallowed-error'], expected });
    }
    return expected;
  }
  function originalStandalone(absolute, skippedFiles) {`;
}

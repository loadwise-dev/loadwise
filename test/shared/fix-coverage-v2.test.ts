import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import requestForgery from '../../lib/security/site-fixes/request-forgery.js';
import injection from '../../lib/security/site-fixes/injection.js';
import exposure from '../../lib/security/site-fixes/exposure.js';
import authCrypto from '../../lib/security/site-fixes/auth-crypto.js';
import fileFixes from '../../lib/security/site-fixes/files.js';
import frontendPerf from '../../lib/performance/site-fixes/frontend-fixes.js';
import { addOptionsArgument } from '../../lib/performance/site-fixes/helpers.js';
import backendPerf from '../../lib/performance/site-fixes/backend-mastery-fixes.js';
import type { SiteFixBuilder, TextEdit } from '../../lib/shared/types.js';

function applyEdits(text: string, edits: readonly TextEdit[]): string {
  let result = text;
  for (const edit of [...edits].sort((a, b) => b.start - a.start)) {
    result = result.slice(0, edit.start) + edit.text + result.slice(edit.end);
  }
  return result;
}

function nodeAtNeedle(sourceFile: ts.SourceFile, needle: string): ts.Node | undefined {
  const offset = sourceFile.text.indexOf(needle);
  if (offset === -1) return undefined;
  let found: ts.Node | undefined;
  function visit(node: ts.Node): void {
    if (node.getStart(sourceFile) <= offset && offset < node.end) {
      found = node;
      ts.forEachChild(node, visit);
    }
  }
  visit(sourceFile);
  return found;
}

function runBuilder(
  builder: SiteFixBuilder,
  ruleId: string,
  code: string,
  needle: string,
  fileName = 'sample.ts',
  findingDetails: Record<string, unknown> = {},
): { after: string; requiresReview: boolean } | undefined {
  const isSource = /\.[cm]?[jt]sx?$/.test(fileName);
  const sourceFile = isSource ? ts.createSourceFile(fileName, code, ts.ScriptTarget.Latest, true) : undefined;
  const node = sourceFile ? nodeAtNeedle(sourceFile, needle) : undefined;
  const line = code.slice(0, Math.max(0, code.indexOf(needle))).split('\n').length;
  const result = builder({
    finding: { ...findingDetails, ruleId, message: '', file: fileName, line, column: 1 },
    node,
    sourceFile,
    text: code,
    load: () => null,
  });
  if (!result?.edits) return undefined;
  return { after: applyEdits(code, result.edits), requiresReview: Boolean(result.requiresReview) };
}

test('client filename fixes preserve optional access by declining to wrap it', () => {
  const rule = 'upload-client-filename';
  for (const access of ['req.file?.originalname', 'req?.file.originalFilename']) {
    assert.equal(runBuilder(requestForgery[rule], rule, `const name = ${access};`, 'original'), undefined);
  }
});

test('filename fixes preserve BOM and handle nullable filename fields', () => {
  const rule = 'upload-client-filename';
  const source = '\uFEFFconst name = file.originalFilename ?? "fallback";';
  const result = runBuilder(requestForgery[rule], rule, source, 'originalFilename');
  assert.ok(result);
  assert.ok(result.after.startsWith("\uFEFFimport path from 'node:path';\n"));
  assert.ok(
    result.requiresReview && result.after.includes("typeof filename === 'string' ? path.win32.basename(filename)"),
  );
  assert.ok(result.after.includes("throw new Error('Invalid filename')"));
  assert.equal(result.after.split('file.originalFilename').length, 2);
});

test('redirect guards parse TypeScript assertions and read the target once', () => {
  for (const target of ['req.query.next as string', 'getRequest().query.next', 'targets[index++]']) {
    const redirect = runBuilder(
      requestForgery['open-redirect'],
      'open-redirect',
      `res.redirect(302, ${target});`,
      'res.redirect',
    );
    assert.ok(redirect?.requiresReview);
    const { diagnostics } = ts.transpileModule(redirect.after, { reportDiagnostics: true });
    assert.deepEqual(diagnostics, []);
    assert.equal(redirect.after.split(target).length, 2);
  }
});

test('security request-forgery fixers: upload-client-filename, open-redirect, path-traversal + no-op', () => {
  const upload = runBuilder(
    requestForgery['upload-client-filename'],
    'upload-client-filename',
    'const n = file.originalname;\n',
    'originalname',
  );
  assert.ok(upload?.after.includes(' : filename)(file.originalname)'));
  assert.equal(
    runBuilder(
      requestForgery['open-redirect'],
      'open-redirect',
      'NextResponse.redirect(target);',
      'NextResponse.redirect',
    ),
    undefined,
  );
  assert.equal(
    runBuilder(requestForgery['upload-client-filename'], 'upload-client-filename', 'const n = 1;\n', '1'),
    undefined,
  );

  const redirect = runBuilder(
    requestForgery['open-redirect'],
    'open-redirect',
    'res.redirect(target);\n',
    'res.redirect',
  );
  assert.ok(
    redirect?.requiresReview &&
      redirect.after.includes("typeof target === 'string' && target.startsWith('/') && !target.startsWith('//')"),
  );
  assert.equal(
    runBuilder(requestForgery['open-redirect'], 'open-redirect', 'res.redirect(getTarget());\n', 'res.redirect'),
    undefined,
  );
  assert.equal(
    runBuilder(requestForgery['open-redirect'], 'open-redirect', "res.redirect('/home');\n", 'res.redirect'),
    undefined,
  );

  const traversal = runBuilder(
    requestForgery['path-traversal'],
    'path-traversal',
    'fs.readFileSync(path.join("/srv", name));\n',
    'fs.readFileSync',
  );
  assert.ok(traversal?.requiresReview && traversal.after.includes('path.basename(name)'));
  // Flattening one of two runtime segments would leave the other able to climb out of the base.
  assert.equal(
    runBuilder(
      requestForgery['path-traversal'],
      'path-traversal',
      'fs.readFileSync(path.join("/srv", req.params.dir, name));\n',
      'fs.readFileSync',
    ),
    undefined,
  );
  const literalLast = runBuilder(
    requestForgery['path-traversal'],
    'path-traversal',
    "fs.readFileSync(path.join('/srv', req.query.dir, 'index.html'));\n",
    'fs.readFileSync',
  );
  assert.ok(
    literalLast?.after.includes(
      "path.join('/srv', path.basename(req.query.dir).replace(/^\\.{0,2}$/, () => { throw new Error('Invalid path segment'); }), 'index.html')",
    ),
  );
  for (const base of ['req.query.root', 'unknownRoot']) {
    assert.equal(
      runBuilder(
        requestForgery['path-traversal'],
        'path-traversal',
        `fs.readFileSync(path.join(${base}, req.query.dir, 'index.html'));`,
        'fs.readFileSync',
      ),
      undefined,
    );
  }
  const uploadWithReqPath = runBuilder(
    requestForgery['upload-client-filename'],
    'upload-client-filename',
    'const n = req.path + file.originalname;\n',
    'originalname',
  );
  assert.ok(uploadWithReqPath?.after.includes("import path from 'node:path';"));
  const uploadAfterShebang = runBuilder(
    requestForgery['upload-client-filename'],
    'upload-client-filename',
    '#!/usr/bin/env node\nconst n = file.originalname;\n',
    'originalname',
  );
  assert.ok(uploadAfterShebang?.after.startsWith("#!/usr/bin/env node\nimport path from 'node:path';\n"));
  const uploadAfterDirective = runBuilder(
    requestForgery['upload-client-filename'],
    'upload-client-filename',
    "'use server';\nconst n = file.originalname;\n",
    'originalname',
  );
  assert.ok(uploadAfterDirective?.after.startsWith("'use server';\nimport path from 'node:path';\n"));
  assert.equal(
    runBuilder(requestForgery['path-traversal'], 'path-traversal', 'fs.readFileSync(name);\n', 'fs.readFileSync'),
    undefined,
  );
});

test('security injection fixers: regex-from-input, pg, mysql, prisma + no-op', () => {
  const nested = runBuilder(
    injection['regex-from-input'],
    'regex-from-input',
    'new Container(text.match(query));',
    'query',
  );
  assert.ok(nested?.after.startsWith('new Container(text.match(String(query).replace('));
  assert.equal(
    runBuilder(injection['regex-from-input'], 'regex-from-input', 'new Container(query);', 'query'),
    undefined,
  );
  const rx = runBuilder(injection['regex-from-input'], 'regex-from-input', 'const re = new RegExp(q);\n', 'q)');
  assert.ok(rx?.requiresReview && rx.after.includes('String(q).replace('));
  assert.equal(
    runBuilder(injection['regex-from-input'], 'regex-from-input', "const re = new RegExp('abc');\n", "'abc'"),
    undefined,
  );

  // The detectors report the SQL text argument, so the builders are anchored on the template.
  const mysql = runBuilder(
    injection['mysql-dynamic-query-text'],
    'mysql-dynamic-query-text',
    'conn.query(`SELECT * FROM u WHERE id = ${id}`);\n',
    '`SELECT',
  );
  assert.ok(mysql?.requiresReview && mysql.after.includes('?') && mysql.after.includes('[id]'));

  const mysqlQuoted = runBuilder(
    injection['mysql-dynamic-query-text'],
    'mysql-dynamic-query-text',
    "conn.query(`SELECT * FROM u WHERE id = '${id}'`);\n",
    '`SELECT',
  );
  assert.ok(mysqlQuoted?.requiresReview && mysqlQuoted.after.includes('"SELECT * FROM u WHERE id = ?", [id]'));

  assert.equal(
    runBuilder(
      injection['mysql-dynamic-query-text'],
      'mysql-dynamic-query-text',
      "conn.query(`SELECT * FROM u WHERE id = '${id}`);\n",
      '`SELECT',
    ),
    undefined,
  );
  // A double-quoted interpolation would become the string literal "?" in MySQL.
  assert.equal(
    runBuilder(
      injection['mysql-dynamic-query-text'],
      'mysql-dynamic-query-text',
      'conn.query(`SELECT * FROM u WHERE name = "${name}"`);\n',
      '`SELECT',
    ),
    undefined,
  );

  const prisma = runBuilder(
    injection['prisma-raw-unsafe-dynamic'],
    'prisma-raw-unsafe-dynamic',
    'prisma.$queryRawUnsafe(`SELECT * FROM u WHERE id = ${id}`);\n',
    '`SELECT',
  );
  assert.ok(prisma?.requiresReview && prisma.after.includes('prisma.$queryRaw`'));
  assert.equal(
    runBuilder(
      injection['prisma-raw-unsafe-dynamic'],
      'prisma-raw-unsafe-dynamic',
      "prisma.$queryRawUnsafe(`SELECT * FROM u WHERE name = '${name}'`);\n",
      '`SELECT',
    ),
    undefined,
  );
});

test('security exposure, auth-crypto, jwt, frontend, and files fixers + idempotency', () => {
  const cors = runBuilder(
    exposure['cors-credentials-any-origin'],
    'cors-credentials-any-origin',
    "cors({ origin: '*', credentials: true });\n",
    "origin: '*'",
  );
  assert.ok(cors?.requiresReview && cors.after.includes('ALLOWED_ORIGINS'));

  const acl = runBuilder(
    exposure['storage-object-public-acl'],
    'storage-object-public-acl',
    "s3.putObject({ ACL: 'public-read' });\n",
    "'public-read'",
  );
  assert.ok(acl?.requiresReview && acl.after.includes("'private'"));

  const log = runBuilder(exposure['secret-in-log'], 'secret-in-log', 'console.log(apiSecret);\n', 'apiSecret');
  assert.equal(log?.after, "console.log('[REDACTED]');\n");
  assert.equal(runBuilder(exposure['secret-in-log'], 'secret-in-log', log?.after ?? '', '[REDACTED]'), undefined);

  const xxe = runBuilder(
    exposure['xml-external-entities'],
    'xml-external-entities',
    'parseXml(xml, { noent: true });\n',
    'noent: true',
  );
  assert.equal(xxe?.after, 'parseXml(xml, { noent: false });\n');
  assert.equal(
    runBuilder(exposure['xml-external-entities'], 'xml-external-entities', xxe?.after ?? '', 'noent: false'),
    undefined,
  );

  const cipher = runBuilder(
    authCrypto['insecure-cipher'],
    'insecure-cipher',
    "createCipheriv('rc4', k, iv);\n",
    'createCipheriv',
    'sample.ts',
    { upgradesToGcm: true },
  );
  assert.ok(cipher?.requiresReview && cipher.after.includes("'aes-256-gcm'"));
  // Fixed-IV and decipher findings are not marked by the detector, so no rename is offered.
  assert.equal(
    runBuilder(authCrypto['insecure-cipher'], 'insecure-cipher', "createCipheriv('rc4', k, iv);\n", 'createCipheriv'),
    undefined,
  );

  const rootFix = (code: string, needle: string) =>
    runBuilder(fileFixes['dockerfile-runs-as-root'], 'dockerfile-runs-as-root', code, needle, 'Dockerfile');
  const source = 'FROM node:20\r\nUSER 10001:10002\r\n  uSeR  0:0  \r\nCMD ["node"]\r\n';
  assert.deepEqual(rootFix(source, 'uSeR'), {
    after: source.replace('0:0', '10001:10002'),
    requiresReview: true,
  });
  for (const [code, needle] of [
    ['FROM node:20\nCMD ["node"]', 'FROM'],
    ['FROM node:20 AS base\nUSER 10001\nFROM base\nUSER root', 'USER root'],
    ['FROM node:20\nUSER app\nUSER root', 'USER root'],
    ['FROM node:20\nUSER 10001\nUSER root\nRUN build', 'USER root'],
    ['# escape=`\nFROM node:20\nUSER 10001\nUSER root\nLABEL value=end``\nRUN build', 'USER root'],
    ['FROM node:20\nUSER 10001\nCOPY <<GUIDE /guide\nUSER root\nGUIDE', 'USER root'],
  ])
    assert.equal(rootFix(code, needle), undefined, code);

  const dfAdd = runBuilder(
    fileFixes['dockerfile-add-remote-url'],
    'dockerfile-add-remote-url',
    'ADD https://example.com/a.tgz /tmp/a.tgz\n',
    'ADD',
    'Dockerfile',
  );
  assert.ok(dfAdd?.requiresReview && dfAdd.after.includes('RUN curl -fsSL'));
  const crlfAdd = runBuilder(
    fileFixes['dockerfile-add-remote-url'],
    'dockerfile-add-remote-url',
    'FROM node:22\r\nADD https://example.com/a.tgz /tmp/a.tgz\r\nCMD ["node"]\r\n',
    'ADD',
    'Dockerfile',
  );
  assert.equal(
    crlfAdd?.after,
    "FROM node:22\r\nRUN curl -fsSL 'https://example.com/a.tgz' -o '/tmp/a.tgz'\r\nCMD [\"node\"]\r\n",
  );
});

test('remote ADD fixes quote literal arguments and leave directory or dynamic targets alone', () => {
  const rule = 'dockerfile-add-remote-url';
  function fix(destination: string) {
    const source = `ADD https://example.com/a?size=1&version=2 ${destination}\n`;
    return runBuilder(fileFixes[rule], rule, source, 'ADD', 'Dockerfile');
  }
  assert.equal(fix('/tmp/a&b')?.after, "RUN curl -fsSL 'https://example.com/a?size=1&version=2' -o '/tmp/a&b'\n");
  for (const directory of ['.', '..', './', '/app/', '/app/.', 'dir/..', '$DEST', "dir/a'b"])
    assert.equal(fix(directory), undefined, directory);
});

test('empty call options follow the opening parenthesis even when a comment contains one', () => {
  const text = 'read /* ( retry */ ();';
  const source = ts.createSourceFile('sample.ts', text, ts.ScriptTarget.Latest, true);
  const statement = source.statements[0];
  assert.ok(ts.isExpressionStatement(statement) && ts.isCallExpression(statement.expression));
  const edit = addOptionsArgument(statement.expression, 'timeout: 500', text);
  assert.equal(applyEdits(text, [edit]), 'read /* ( retry */ ({ timeout: 500 });');
});

test('fetch cleanup preserves existing bindings and requires review of cancellation handling', () => {
  const rule = 'react-fetch-in-effect-no-abort';
  for (const [call, expected] of [
    [
      'fetch(url /* keep, retry */,).then(render)',
      'fetch(url /* keep, retry */, { signal: controller2.signal },).then(render)',
    ],
    [
      "fetch(url, { method: 'GET' /* keep, retry */, })",
      "fetch(url, { method: 'GET' /* keep, retry */, signal: controller2.signal, })",
    ],
  ]) {
    const source = `function Panel(controller) { useEffect(() => { controller.abort(); ${call}; }, [url]); }`;
    const fix = runBuilder(frontendPerf[rule], rule, source, 'fetch(');
    assert.ok(fix?.requiresReview);
    assert.ok(fix.after.includes('const controller2 = new AbortController();'));
    assert.ok(fix.after.includes('controller.abort();'));
    assert.ok(fix.after.includes(expected));
    assert.ok(fix.after.includes('return () => controller2.abort();'));
  }

  const conditionalAfterFetch =
    "function Panel(props: { id: string; skip: boolean }) { useEffect(() => { fetch('/route/' + props.id).catch(() => {}); if (props.skip) return; void props.id; }, [props.id, props.skip]); }";
  assert.equal(runBuilder(frontendPerf[rule], rule, conditionalAfterFetch, 'fetch('), undefined);

  const earlyBeforeFetch =
    "function Panel(props: { id: string; skip: boolean }) { useEffect(() => { if (props.skip) return; fetch('/route/' + props.id).catch(() => {}); }, [props.id, props.skip]); }";
  const earlyFix = runBuilder(frontendPerf[rule], rule, earlyBeforeFetch, 'fetch(');
  assert.ok(earlyFix);
  assert.ok(earlyFix.after.includes('if (props.skip) return;'));
  assert.ok(earlyFix.after.includes('return () => controller.abort();'));

  const returnBeforeFinallyFetch =
    'function Panel(props: { url: string }) { useEffect(() => { try { return; } finally { fetch(props.url).catch(() => {}); } }, [props.url]); }';
  assert.equal(runBuilder(frontendPerf[rule], rule, returnBeforeFinallyFetch, 'fetch('), undefined);

  const returnBeforeNestedDeclaration =
    'function Panel(props: { url: string }) { useEffect(() => { startRequest(); return; function startRequest() { fetch(props.url).catch(() => {}); } }, [props.url]); }';
  assert.equal(runBuilder(frontendPerf[rule], rule, returnBeforeNestedDeclaration, 'fetch('), undefined);

  const nestedReturn =
    "function Panel(props: { id: string }) { useEffect(() => { fetch('/route/' + props.id).then((res) => { return res.json(); }); }, [props.id]); }";
  const nestedFix = runBuilder(frontendPerf[rule], rule, nestedReturn, 'fetch(');
  assert.ok(nestedFix);
  assert.ok(nestedFix.after.includes('return () => controller.abort();'));
});

test('listener cleanup preserves capture and withholds edits for mutable targets or unknown options', () => {
  const rule = 'dom-listener-without-cleanup';
  const fix = (site: string, rest = '') =>
    runBuilder(frontendPerf[rule], rule, `useEffect(() => { ${site}; ${rest} }, []);`, 'addEventListener');
  for (const options of ['true', '{ capture: true, passive: false }']) {
    const edited = fix(`window.addEventListener('click', handler, ${options})`);
    assert.ok(edited?.after.includes("window.removeEventListener('click', handler, true)"));
  }
  assert.equal(fix("ref.current.addEventListener('click', handler, true)", 'ref.current = replacement;'), undefined);
  assert.equal(fix("window.addEventListener('click', handler, options)"), undefined);
  assert.equal(
    fix("window.addEventListener('click', handler)", "return () => window.removeEventListener('click', handler);"),
    undefined,
  );
});

test('structured redaction preserves surrounding fields and does not discard effectful arguments', () => {
  const rule = 'secret-in-log';
  for (const [input, expected] of [
    ['{ requestId, password }', "{ requestId, password: '[REDACTED]' }"],
    ['{ requestId, password: value }', "{ requestId, password: '[REDACTED]' }"],
  ])
    assert.equal(
      runBuilder(exposure[rule], rule, `logger.info(${input});`, 'password')?.after,
      `logger.info(${expected});`,
    );
  assert.equal(runBuilder(exposure[rule], rule, 'logger.info(next() || password);', 'password'), undefined);
});

test('performance & maintainability new fixers + idempotency + no-op', () => {
  const fetchFix = runBuilder(
    frontendPerf['react-fetch-in-effect-no-abort'],
    'react-fetch-in-effect-no-abort',
    "useEffect(() => {\n  fetch('/api');\n}, []);\n",
    'fetch(',
  );
  assert.ok(fetchFix?.after.includes('new AbortController()') && fetchFix.after.includes('controller.abort()'));
  assert.equal(
    runBuilder(
      frontendPerf['react-fetch-in-effect-no-abort'],
      'react-fetch-in-effect-no-abort',
      fetchFix?.after ?? '',
      'fetch(',
    ),
    undefined,
  );

  const awareFix = runBuilder(
    frontendPerf['react-fetch-in-effect-no-abort'],
    'react-fetch-in-effect-no-abort',
    "useEffect(() => {\n  fetch('/api').then(render).catch((err) => { if (err.name === 'AbortError') return; report(err); });\n}, []);\n",
    'fetch(',
  );
  assert.ok(awareFix?.after.includes('controller.abort()'));
  assert.equal(Boolean(awareFix?.requiresReview), false);

  const rethrowAwareFix = runBuilder(
    frontendPerf['react-fetch-in-effect-no-abort'],
    'react-fetch-in-effect-no-abort',
    "useEffect(() => {\n  fetch('/api').then(render).catch((err) => { if (err.name === 'AbortError') throw err; report(err); });\n}, []);\n",
    'fetch(',
  );
  assert.equal(rethrowAwareFix?.requiresReview, true);

  const outerTryFix = runBuilder(
    frontendPerf['react-fetch-in-effect-no-abort'],
    'react-fetch-in-effect-no-abort',
    "useEffect(() => {\n  try {\n    void (async () => {\n      await fetch('/api');\n    })();\n  } catch (err) {\n    if (err.name !== 'AbortError') report(err);\n  }\n}, []);\n",
    'fetch(',
  );
  assert.equal(outerTryFix?.requiresReview, true);

  const fulfillOnlyFix = runBuilder(
    frontendPerf['react-fetch-in-effect-no-abort'],
    'react-fetch-in-effect-no-abort',
    "useEffect(() => {\n  fetch('/api').then(render);\n}, []);\n",
    'fetch(',
  );
  assert.equal(fulfillOnlyFix?.requiresReview, true);

  const unrelatedSignalFix = runBuilder(
    frontendPerf['react-fetch-in-effect-no-abort'],
    'react-fetch-in-effect-no-abort',
    "useEffect(() => {\r\n  fetch('/api').catch((err) => { if (signal.aborted) return; throw err; });\r\n}, [signal]);\r\n",
    'fetch(',
  );
  assert.equal(unrelatedSignalFix?.requiresReview, true);

  const thenRejectionOnlyFix = runBuilder(
    frontendPerf['react-fetch-in-effect-no-abort'],
    'react-fetch-in-effect-no-abort',
    "useEffect(() => {\r\n  fetch('/api').then((response) => response.json(), (err) => { if (err.name === 'AbortError') return; throw err; });\r\n}, []);\r\n",
    'fetch(',
  );
  assert.equal(thenRejectionOnlyFix?.requiresReview, true);

  const continuationFix = runBuilder(
    frontendPerf['react-fetch-in-effect-no-abort'],
    'react-fetch-in-effect-no-abort',
    "useEffect(() => {\n  fetch('/api')\n    .catch((err) => { if (err.name === 'AbortError') return; throw err; })\n    .then((response) => response.json());\n}, []);\n",
    'fetch(',
  );
  assert.equal(continuationFix?.requiresReview, true);

  const rewrappedCatchFix = runBuilder(
    frontendPerf['react-fetch-in-effect-no-abort'],
    'react-fetch-in-effect-no-abort',
    "useEffect(() => {\n  void (async () => {\n    try {\n      try {\n        await fetch('/api');\n      } catch (err) {\n        throw new Error('request failed', { cause: err });\n      }\n    } catch (err) {\n      if (err.name !== 'AbortError') throw err;\n    }\n  })();\n}, []);\n",
    'fetch(',
  );
  assert.equal(rewrappedCatchFix?.requiresReview, true);

  const domFix = runBuilder(
    frontendPerf['dom-listener-without-cleanup'],
    'dom-listener-without-cleanup',
    "useEffect(() => {\n  window.addEventListener('resize', onResize);\n}, []);\n",
    'addEventListener',
  );
  assert.ok(domFix?.after.includes("window.removeEventListener('resize', onResize)"));
  assert.equal(
    runBuilder(
      frontendPerf['dom-listener-without-cleanup'],
      'dom-listener-without-cleanup',
      domFix?.after ?? '',
      'addEventListener',
    ),
    undefined,
  );

  const ngFix = runBuilder(
    frontendPerf['angular-subscribe-without-cleanup'],
    'angular-subscribe-without-cleanup',
    "import { takeUntilDestroyed } from '@angular/core/rxjs-interop';\nclass C { constructor() { src$.subscribe(() => {}); } }\n",
    'subscribe',
  );
  assert.ok(ngFix?.requiresReview && ngFix.after.includes('.pipe(takeUntilDestroyed()).subscribe'));

  assert.equal(
    runBuilder(
      frontendPerf['angular-subscribe-without-cleanup'],
      'angular-subscribe-without-cleanup',
      "import { takeUntilDestroyed } from './local';\nclass C { constructor() { src$.subscribe(() => {}); } }\n",
      'subscribe',
    ),
    undefined,
    'non-angular takeUntilDestroyed import must not be used',
  );
  assert.equal(
    runBuilder(
      frontendPerf['angular-subscribe-without-cleanup'],
      'angular-subscribe-without-cleanup',
      "import { takeUntilDestroyed } from '@angular/core/rxjs-interop';\nclass C { ngOnInit() { src$.subscribe(() => {}); } }\n",
      'subscribe',
    ),
    undefined,
    'ngOnInit without DestroyRef must not generate argumentless takeUntilDestroyed()',
  );
  const ngOnInitWithDestroyRef = runBuilder(
    frontendPerf['angular-subscribe-without-cleanup'],
    'angular-subscribe-without-cleanup',
    "import { DestroyRef } from '@angular/core';\nimport { takeUntilDestroyed } from '@angular/core/rxjs-interop';\nclass C { constructor(private readonly destroyRef: DestroyRef) {} ngOnInit() { src$.pipe(map(Boolean)).subscribe(() => {}); } }\n",
    'subscribe',
  );
  assert.ok(
    ngOnInitWithDestroyRef?.after.includes('.pipe(map(Boolean), takeUntilDestroyed(this.destroyRef)).subscribe'),
    'ngOnInit with injected DestroyRef preserves existing operators and passes this.destroyRef',
  );
  const staticDestroyRefSkipped = runBuilder(
    frontendPerf['angular-subscribe-without-cleanup'],
    'angular-subscribe-without-cleanup',
    "import { DestroyRef } from '@angular/core';\nimport { takeUntilDestroyed } from '@angular/core/rxjs-interop';\nclass C { static sharedRef: DestroyRef = root.get(DestroyRef); constructor(private readonly destroyRef: DestroyRef) {} ngOnInit() { src$.subscribe(() => {}); } }\n",
    'subscribe',
  );
  assert.ok(
    staticDestroyRefSkipped?.after.includes('takeUntilDestroyed(this.destroyRef)') &&
      !staticDestroyRefSkipped.after.includes('this.sharedRef'),
    'static DestroyRef fields are skipped in favor of the instance DestroyRef',
  );
  const aliasedDestroyRef = runBuilder(
    frontendPerf['angular-subscribe-without-cleanup'],
    'angular-subscribe-without-cleanup',
    "import { DestroyRef as AngularDestroyRef } from '@angular/core';\nimport { takeUntilDestroyed } from '@angular/core/rxjs-interop';\nclass DestroyRef {}\nclass C { unrelated: DestroyRef = new DestroyRef(); constructor(private readonly destroyRef: AngularDestroyRef) {} ngOnInit() { src$.subscribe(() => {}); } }\n",
    'subscribe',
  );
  assert.ok(
    aliasedDestroyRef?.after.includes('takeUntilDestroyed(this.destroyRef)') &&
      !aliasedDestroyRef.after.includes('this.unrelated'),
    'only the Angular DestroyRef binding (including aliases) is accepted',
  );
  const ninePipeOperators = runBuilder(
    frontendPerf['angular-subscribe-without-cleanup'],
    'angular-subscribe-without-cleanup',
    `import { takeUntilDestroyed } from '@angular/core/rxjs-interop';\nclass C { constructor() { src$.pipe(${Array(9).fill('tap()').join(', ')}).subscribe(() => {}); } }\n`,
    'subscribe',
  );
  assert.ok(
    ninePipeOperators?.after.includes('tap()).pipe(takeUntilDestroyed()).subscribe'),
    'nine-operator pipes get a separate pipe so the element type is preserved',
  );

  const barrel = runBuilder(
    frontendPerf['frontend-barrel-heavy-import'],
    'frontend-barrel-heavy-import',
    "import { debounce } from 'lodash';\n",
    'lodash',
  );
  assert.equal(barrel, undefined, 'a builder without project module evidence leaves the import manual');

  const comp = runBuilder(
    backendPerf['express-missing-compression'],
    'express-missing-compression',
    "import express from 'express';\nconst app = express();\napp.listen(3000);\n",
    'app.listen',
  );
  assert.ok(comp?.requiresReview && comp.after.includes('app.use(compression());'));
});

test('path builders withhold rewrites in CommonJS or when the imported path is shadowed', () => {
  for (const [ruleId, text, needle] of [
    ['upload-client-filename', 'file.originalname', 'originalname'],
    ['path-traversal', 'fs.readFileSync(path.join("/srv", name))', 'fs.readFileSync'],
  ]) {
    const builder = requestForgery[ruleId];
    const source = "import * as path from 'node:path';\n";
    const run = (prefix: string, parameters: string, filename: string) =>
      runBuilder(
        builder,
        ruleId,
        prefix + 'function inspect(' + parameters + ') { return ' + text + '; }',
        needle,
        filename,
      );
    assert.ok(
      run(source, '', 'sample.ts')?.after.includes(
        ruleId === 'upload-client-filename' ? 'path.win32.basename(' : 'path.basename(',
      ),
    );
    assert.equal(run(source, 'path', 'sample.ts'), undefined);
    assert.equal(run('', '', 'sample.cjs'), undefined);
    assert.equal(run("import path from './local';", '', 'sample.ts'), undefined);
  }
});

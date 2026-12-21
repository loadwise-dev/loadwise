import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import zlib from 'node:zlib';
import ts from 'typescript';
import { lint, withProgram } from '../helpers.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import backendFixes from '../../../lib/performance/site-fixes/backend-mastery-fixes.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import type { Finding, TextEdit } from '../../../lib/shared/types.js';

const expressTypes = `
  export interface Request { body: unknown }
  export interface Response { send(body: unknown): void }
  export interface Application {
    use(handler: unknown): void;
    post(path: string, handler: (req: Request, res: Response) => unknown): void;
    listen(port: number): unknown;
  }
  declare function express(): Application;
  export default express;
`;

const files = {
  'node_modules/express/index.d.ts': expressTypes,
  'node_modules/sharp/index.d.ts': `
    interface Sharp { resize(width: number): Sharp; toBuffer(): Promise<Uint8Array> }
    declare function sharp(input: unknown): Sharp;
    export default sharp;
  `,
  'node_modules/puppeteer/index.d.ts': 'export interface Page { pdf(): Promise<Uint8Array> }',
  'node_modules/pdf-lib/index.d.ts': 'export declare class PDFDocument { static create(): Promise<PDFDocument> }',
};

function findings(source: string, ruleId: string, extraFiles = {}) {
  return lint(source, { ...files, ...extraFiles }).filter((finding: Finding) => finding.ruleId === ruleId);
}

const expressServer = "import express from 'express';\nconst app = express();\napp.listen(3000);\n";

test('reports an Express app listening without compression, always as contextual', () => {
  const found = findings(expressServer, 'express-missing-compression');
  assert.equal(found.length, 1);
  assert.match(found[0].contextualReason ?? '', /reverse prox/i);
});

test('stays quiet when the project registers compression middleware', () => {
  const found = findings(expressServer, 'express-missing-compression', {
    'middleware.ts': "import compression from 'compression';\nexport const compress = compression;",
  });
  assert.deepEqual(found, []);
});

test('stays quiet for another listen() in an Express file when express is untyped', () => {
  const found = lint(
    [
      "import express from 'express';",
      "import { Server } from 'socket.io';",
      'const app = express();',
      'const io = new Server();',
      'io.listen(3001);',
      'app.listen(3000);',
    ].join('\n'),
  ).filter((finding: Finding) => finding.ruleId === 'express-missing-compression');
  assert.equal(found.length, 1);
  assert.equal(found[0].line, 6);
});

test('stays quiet for an Express server started by a test file', () => {
  const found = lint('', { ...files, 'app.test.ts': expressServer }).filter(
    (finding: Finding) => finding.ruleId === 'express-missing-compression',
  );
  assert.deepEqual(found, []);
});

test('request rules keep test-directory exemptions for absolute markerless inputs', (context) => {
  const root = path.join(path.parse(process.cwd()).root, 'loadwise-markerless-request-fixture');
  const virtualRoot = packagePath('test/performance/virtual-project');
  const virtualPath = (file: string) => path.relative(virtualRoot, path.join(root, file));
  const markerlessTest = '__tests__/server.ts';
  const production = '__tests__/service/server.ts';
  const markerlessProduction = 'src/server.ts';
  const source = [
    expressServer.replace('listen(3000)', 'listen(0)'),
    "import { hash } from 'bcryptjs';",
    'export const measure = (value: string) => hash(value, 10);',
  ].join('\n');
  const fixtures = {
    [virtualPath(markerlessTest)]: source,
    [virtualPath(production)]: source,
    [virtualPath(markerlessProduction)]: source,
    [virtualPath('node_modules/express/index.d.ts')]: expressTypes,
    [virtualPath('node_modules/bcryptjs/index.d.ts')]:
      'export declare function hash(value: string, cost: number): Promise<string>;',
  };
  const rules = ['express-missing-compression', 'password-hash-pure-js'];
  withProgram('export {};', fixtures, (program) => {
    context.mock.method(
      fs,
      'existsSync',
      (filename: fs.PathLike) => filename === path.join(root, '__tests__/service/package.json'),
    );
    const reported = (file: string) => {
      const sourceFile = program
        .getSourceFiles?.()
        .find((entry) => path.normalize(entry.fileName) === path.join(root, file));
      assert.ok(sourceFile);
      return analyzeFile(program, sourceFile)
        .filter(({ ruleId }) => rules.includes(ruleId))
        .map(({ ruleId }) => ruleId)
        .sort();
    };
    assert.deepEqual(reported(production), rules);
    assert.deepEqual(reported(markerlessProduction), rules);
    assert.deepEqual(reported(markerlessTest), []);
  });
});

test('reports sharp and puppeteer PDF rendering inside a request handler as contextual', () => {
  const found = findings(
    [
      "import express from 'express';",
      "import sharp from 'sharp';",
      "import type { Page } from 'puppeteer';",
      'declare const page: Page;',
      'const app = express();',
      "app.post('/avatar', async (req, res) => { res.send(await sharp(req.body).resize(256).toBuffer()); });",
      "app.post('/invoice', async (req, res) => { res.send(await page.pdf()); });",
    ].join('\n'),
    'heavy-media-in-request-handler',
  );
  assert.equal(found.length, 2);
  assert.ok(found.every((finding: Finding) => finding.contextualReason));
});

test('stays quiet outside handlers, for cheap pdf-lib calls and for a project function named sharp', () => {
  const found = findings(
    [
      "import express from 'express';",
      "import { PDFDocument } from 'pdf-lib';",
      'function sharp(value: unknown) { return value; }',
      'const app = express();',
      "app.post('/doc', async (req, res) => { res.send([await PDFDocument.create(), sharp(req.body)]); });",
      "export async function worker(input: Uint8Array) { return (await import('sharp')).default(input); }",
    ].join('\n'),
    'heavy-media-in-request-handler',
  );
  assert.deepEqual(found, []);
});

test('reports an untyped sharp import inside a request handler', () => {
  const found = lint(
    [
      "import sharp from 'sharp';",
      'export async function upload(req: any, res: any) { res.send(await sharp(req.body).toBuffer()); }',
    ].join('\n'),
  ).filter((finding: Finding) => finding.ruleId === 'heavy-media-in-request-handler');
  assert.equal(found.length, 1);
});

function applyCompressionFix(source: string): string | undefined {
  const sourceFile = ts.createSourceFile('server.ts', source, ts.ScriptTarget.ES2022, true);
  let listenNode: ts.Node | undefined;
  (function visit(node: ts.Node): void {
    if (listenNode) return;
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.name.text === 'listen'
    ) {
      listenNode = node.expression;
    }
    ts.forEachChild(node, visit);
  })(sourceFile);
  assert.ok(listenNode);
  const fix = backendFixes['express-missing-compression']({
    finding: { file: 'server.ts', line: 1, ruleId: 'express-missing-compression', message: '' },
    node: listenNode,
    sourceFile,
    text: source,
    load: () => null,
  });
  if (!fix?.edits) return undefined;
  let result = source;
  for (const edit of [...fix.edits].sort((a: TextEdit, b: TextEdit) => b.start - a.start)) {
    result = result.slice(0, edit.start) + edit.text + result.slice(edit.end);
  }
  return result;
}

test('an unused CommonJS compression binding is reused for middleware', () => {
  const source = [
    "const express = require('express');",
    "const gzip = require('compression');",
    'const app = express();',
    'app.listen(0);',
  ].join('\n');
  const fixed = applyCompressionFix(source);
  assert.ok(fixed?.includes('app.use(gzip());'));
  assert.equal(fixed?.split("require('compression')").length, 2);
});

test('express-missing-compression fix registers compression after app creation and before routes', () => {
  const source = [
    "import express from 'express';",
    'const app = express();',
    "app.get('/report', (_req, res) => {",
    "  res.send('compressible-'.repeat(40));",
    '});',
    'app.listen(0);',
  ].join('\n');
  const fixed = applyCompressionFix(source);
  assert.ok(fixed);
  assert.ok(fixed.indexOf('app.use(compression());') > fixed.indexOf('const app = express();'));
  assert.ok(fixed.indexOf('app.use(compression());') < fixed.indexOf("app.get('/report'"));
  assert.equal(applyCompressionFix(fixed), undefined);

  const runFixture = (code: string) => {
    const js = ts.transpileModule(code, { compilerOptions: { module: ts.ModuleKind.CommonJS } }).outputText;
    let routeResponse: { encoding?: string; body: Buffer | string } | undefined;
    const middlewares: Array<
      (req: { headers: Record<string, string> }, res: { send(b: string): void }, next: () => void) => void
    > = [];
    const expressShim = () => ({
      use(fn: (typeof middlewares)[number]) {
        middlewares.push(fn);
      },
      get(_path: string, handler: (req: { headers: Record<string, string> }, res: { send(b: string): void }) => void) {
        middlewares.push((req, res) => handler(req, res));
      },
      listen(_port: number) {
        const headers: Record<string, string> = {};
        let body: Buffer | string = '';
        let sent = false;
        const req = { headers: { 'accept-encoding': 'gzip' } };
        const res = {
          setHeader(name: string, value: string) {
            headers[name.toLowerCase()] = value;
          },
          send(chunk: string) {
            if (sent) return;
            sent = true;
            body = chunk;
            routeResponse = { encoding: headers['content-encoding'], body };
          },
        };
        let index = 0;
        const next = () => {
          if (sent) return;
          const layer = middlewares[index++];
          if (layer) layer(req, res, next);
        };
        next();
      },
    });
    const compressionShim =
      () =>
      (
        req: { headers: Record<string, string> },
        res: { setHeader(k: string, v: string): void; send(b: string): void },
        next: () => void,
      ) => {
        const originalSend = res.send.bind(res);
        res.send = (chunk: string) => {
          if ((req.headers['accept-encoding'] ?? '').includes('gzip')) {
            res.setHeader('content-encoding', 'gzip');
            const compressed = zlib.gzipSync(Buffer.from(chunk));
            routeResponse = { encoding: 'gzip', body: compressed };
            return;
          }
          originalSend(chunk);
        };
        next();
      };
    const requireShim = (specifier: string) => {
      if (specifier === 'express') return expressShim;
      if (specifier === 'compression') return compressionShim;
      throw new Error(`unexpected import: ${specifier}`);
    };
    Function('require', 'exports', js)(requireShim, {});
    return routeResponse;
  };

  const beforeResult = runFixture(source);
  assert.equal(beforeResult?.encoding, undefined);
  const afterResult = runFixture(fixed);
  assert.equal(afterResult?.encoding, 'gzip');
  assert.ok(Buffer.isBuffer(afterResult?.body));
  assert.equal(zlib.gunzipSync(afterResult.body).toString('utf8'), 'compressible-'.repeat(40));
});

test('express-missing-compression fix preserves existing compression imports and rejects ambiguous initialization', () => {
  const existingImport = [
    "import express from 'express';",
    "import compress from 'compression';",
    'const app = express();',
    "app.get('/ping', (_req, res) => res.send('ok'));",
    'app.listen(3000);',
  ].join('\n');
  const withExisting = applyCompressionFix(existingImport);
  assert.ok(withExisting);
  assert.equal(withExisting.match(/from 'compression'/g)?.length, 1);
  assert.match(withExisting, /const app = express\(\);\napp\.use\(compress\(\)\);/);

  const alreadyConfigured = [
    "import express from 'express';",
    "import compress from 'compression';",
    'const app = express();',
    'app.use(compress());',
    'app.listen(3000);',
  ].join('\n');
  assert.equal(applyCompressionFix(alreadyConfigured), undefined);

  for (const ambiguous of [
    "import express from 'express';\nconst app = createApp();\napp.listen(3000);\n",
    "import express from 'express';\nlet app;\nif (process.env.WEB) { app = express(); }\napp?.listen(3000);\n",
    "import express from 'express';\nexpress().listen(3000);\n",
    "import express from 'express';\nexport function start(app: ReturnType<typeof express>) { app.listen(3000); }\n",
  ]) {
    assert.equal(applyCompressionFix(ambiguous), undefined, ambiguous);
  }
});

test('express-missing-compression fix declares a CommonJS require before the middleware', () => {
  const lateRequire = [
    "const express = require('express');",
    'const app = express();',
    "const routes = require('./routes');",
    "app.use('/', routes);",
    'app.listen(3000);',
  ].join('\n');
  const fixedLate = applyCompressionFix(lateRequire);
  assert.ok(fixedLate);
  assert.ok(fixedLate.indexOf("require('compression')") < fixedLate.indexOf('app.use(compression());'));
  assert.ok(fixedLate.indexOf('app.use(compression());') < fixedLate.indexOf("app.use('/', routes)"));

  const laterBinding = [
    "const express = require('express');",
    'const app = express();',
    "const compression = require('compression');",
    'app.listen(3000);',
  ].join('\n');
  // The later binding is not reusable and its name is taken, so no edit is offered.
  assert.equal(applyCompressionFix(laterBinding), undefined);
});

test('express-missing-compression fix sees a later shrink-ray import and withholds on destructured app reassignment', () => {
  const shrinkRayAfterCompression = [
    "import express from 'express';",
    "import compression from 'compression';",
    "import shrinkRay from 'shrink-ray-current';",
    'const app = express();',
    'app.use(shrinkRay({ threshold: 0 }));',
    'app.listen(3000);',
  ].join('\n');
  assert.equal(applyCompressionFix(shrinkRayAfterCompression), undefined);

  const destructured = [
    "import express from 'express';",
    'let app = express();',
    '[app] = [express()];',
    "app.get('/', (_request, response) => response.send('hello'));",
    'app.listen(3000);',
  ].join('\n');
  assert.equal(applyCompressionFix(destructured), undefined);
  assert.equal(
    applyCompressionFix(destructured.replace('[app] = [express()];', '({ app } = { app: express() });')),
    undefined,
  );
});

test('the added compression require leaves the comment on the last require', () => {
  const source = [
    "const express = require('express'); // eslint-disable-line",
    'const app = express();',
    'app.listen(0);',
  ].join('\n');
  assert.ok(
    applyCompressionFix(source)?.includes("// eslint-disable-line\nconst compression = require('compression');\n"),
  );
});

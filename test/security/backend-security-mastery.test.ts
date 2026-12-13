import { test } from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import ts from 'typescript';
import { packagePath } from '../../lib/shared/package-root.js';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import { checkCall } from '../../lib/security/exposure/backend-security-mastery.js';
import type { SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import { reasonOf } from '../types/finding-reason.js';
import { tempProject } from '../shared/temp-project.js';

const analyzeFile = createAnalyzer([{ checks: { CallExpression: [checkCall] } }]);
const ruleId = 'express-missing-helmet';

const expressTypes = [
  'export interface Application { use(handler: unknown): void; listen(port: number): unknown }',
  'declare function express(): Application;',
  'export default express;',
].join('\n');
const nestTypes = [
  'export declare class NestFactory {',
  '  static create(module: unknown): Promise<{ use(handler: unknown): void; listen(port: number): Promise<void> }>;',
  '  static createMicroservice(module: unknown, options: unknown): Promise<{ listen(): Promise<void> }>;',
  '}',
].join('\n');
const files = {
  'node_modules/express/index.d.ts': expressTypes,
  'node_modules/@nestjs/core/index.d.ts': nestTypes,
  'node_modules/helmet/index.d.ts': 'declare function helmet(): unknown; export default helmet;',
};

function findings(source: string, extraFiles = {}, typed = true) {
  const projectFiles = typed ? { ...files, ...extraFiles } : extraFiles;
  return withProgram(source, projectFiles, (program: ProgramAdapter, sourceFile: SourceFile) =>
    analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId),
  );
}

const expressServer = "import express from 'express';\nconst app = express();\napp.listen(3000);\n";
const nestServer =
  "import { NestFactory } from '@nestjs/core';\nasync function main() {\n  const app = await NestFactory.create({});\n  await app.listen(3000);\n}\nmain();\n";

test('an Express app listening without helmet is reported, always as contextual', () => {
  for (const typed of [true, false]) {
    const found = findings(expressServer, {}, typed);
    assert.equal(found.length, 1, `typed=${typed}`);
    assert.match(reasonOf(found[0]), /reverse prox/i);
  }
});

test('server path scope keeps the edge advisory for a specs folder', () => {
  const outside = path.join(path.parse(process.cwd()).root, 'loadwise-unanchored-test-fixture', '__tests__/server.ts');
  const virtualPath = path.relative(packagePath('test/performance/virtual-project'), outside).replaceAll('\\', '/');
  const filenames = [
    'src/specs/server.ts',
    'src/stories/server.ts',
    'src/integration-tests/server.ts',
    'src/__tests__/server.ts',
    virtualPath,
  ];
  const sources = Object.fromEntries(filenames.map((file) => [file, expressServer]));
  withProgram('export {};', { ...files, ...sources }, (program) => {
    for (const [index, file] of filenames.entries()) {
      const sourceFile = program
        .getSourceFiles?.()
        .find((candidate) =>
          file === virtualPath
            ? path.normalize(candidate.fileName) === outside
            : candidate.fileName.replaceAll('\\', '/').endsWith(file),
        );
      assert.ok(sourceFile);
      const flags = analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId);
      assert.equal(flags.length, index === 0 ? 1 : 0, file);
      if (flags[0]) assert.match(reasonOf(flags[0]), /reverse prox/i);
    }
  });
});

test('a NestJS app listening without helmet is reported', () => {
  for (const typed of [true, false]) assert.equal(findings(nestServer, {}, typed).length, 1, `typed=${typed}`);
});

test('helmet, other header middleware or hand-set headers anywhere in the project silence the rule', () => {
  const handlers = [
    "import helmet from 'helmet';\nexport const secure = helmet();",
    "import helmet from '@fastify/helmet';\nexport const secure = helmet;",
    "export const headers = (res: { setHeader(name: string, value: string): void }) => res.setHeader('X-Content-Type-Options', 'nosniff');",
  ];
  for (const handler of handlers) {
    assert.deepEqual(findings(expressServer, { 'security.ts': handler }), [], handler);
    assert.deepEqual(findings(nestServer, { 'security.ts': handler }), [], handler);
  }
});

test('other listen() calls and servers of no recognized framework are clean', () => {
  const socketFile = [
    "import express from 'express';",
    "import { Server } from 'socket.io';",
    'const app = express();',
    'app.use(1);',
    'const io = new Server();',
    'io.listen(3001);',
  ].join('\n');
  assert.deepEqual(findings(socketFile, {}, false), []);
  assert.deepEqual(findings('import http from "node:http";\nhttp.createServer().listen(3000);'), []);
  assert.deepEqual(findings('declare const app: { listen(port: number): void };\napp.listen(3000);'), []);
});

const fastifyServer =
  "import Fastify from 'fastify';\nconst app = Fastify({ logger: true });\napp.listen({ port: 3000 });\n";
const fastifyRequireServer = "const fastify = require('fastify')({ logger: true });\nfastify.listen({ port: 3000 });\n";
const nestFastifyServer =
  "import { NestFactory } from '@nestjs/core';\nimport { FastifyAdapter } from '@nestjs/platform-fastify';\nconst app = await NestFactory.create({}, new FastifyAdapter());\nawait app.listen(3000);\n";
const koaServer = "import Koa from 'koa';\nconst app = new Koa();\napp.listen(3000);\n";
const honoServer =
  "import { serve } from '@hono/node-server';\nimport { Hono } from 'hono';\nconst app = new Hono();\nserve({ fetch: app.fetch, port: 3000 });\n";

test('Fastify, NestJS on Fastify, Koa and Hono on Node servers without header middleware are reported', () => {
  const servers: [string, RegExp][] = [
    [fastifyServer, /@fastify\/helmet/],
    [fastifyRequireServer, /@fastify\/helmet/],
    [nestFastifyServer, /@fastify\/helmet/],
    [koaServer, /koa-helmet/],
    [honoServer, /hono\/secure-headers/],
  ];
  for (const [server, advice] of servers) {
    const found = findings(server, {}, false);
    assert.equal(found.length, 1, server);
    assert.match(found[0].message, advice);
    assert.match(reasonOf(found[0]), /reverse prox/i);
  }
});

test('each framework header middleware silences its server', () => {
  const handled: [string, string][] = [
    [fastifyServer, "import helmet from '@fastify/helmet';\nexport default helmet;"],
    [nestFastifyServer, "import helmet from '@fastify/helmet';\nexport default helmet;"],
    [koaServer, "import helmet from 'koa-helmet';\nexport default helmet;"],
    [honoServer, "import { secureHeaders } from 'hono/secure-headers';\nexport default secureHeaders;"],
  ];
  for (const [server, middleware] of handled)
    assert.deepEqual(findings(server, { 'plugins/security.ts': middleware }, false), []);
});

test('look-alike starts of other servers stay quiet', () => {
  const lookAlikes = [
    // A project factory that shares the name is not the fastify package.
    "import fastifyTypes from 'fastify';\nimport { Fastify } from './app.js';\nconst app = Fastify();\napp.listen({ port: 3000 });\n",
    // Koa served through node:http has no listen() on the Koa app.
    "import Koa from 'koa';\nimport http from 'node:http';\nconst app = new Koa();\nhttp.createServer(app.callback()).listen(3000);\n",
    // Hono on Workers, Bun or Deno: the runtime serves the exported app.
    "import { Hono } from 'hono';\nconst app = new Hono();\nexport default app;\n",
    "import { Hono } from 'hono';\nimport { serve } from './serve.js';\nconst app = new Hono();\nserve({ fetch: app.fetch });\n",
  ];
  for (const source of lookAlikes) assert.deepEqual(findings(source, {}, false), [], source);
});

test('a NestJS microservice is not an HTTP server, typed or untyped', () => {
  const microservice =
    "import { NestFactory } from '@nestjs/core';\nconst app = await NestFactory.createMicroservice({}, { transport: 1 });\nawait app.listen();\n";
  for (const typed of [true, false]) assert.deepEqual(findings(microservice, {}, typed), [], `typed=${typed}`);
});

test('header middleware counts only in a non-test source of the server package', (context) => {
  const root = tempProject(context, {
    'apps/admin/package.json': '{ "name": "admin" }',
    'apps/admin/security.ts': "import helmet from 'helmet';\nexport const secure = helmet();",
    'apps/api/package.json': '{ "name": "api" }',
    'apps/api/server.ts': expressServer,
    'apps/public/package.json': '{ "name": "public" }',
    'apps/public/server.ts':
      "import { secure } from '../admin/security.js';\n" +
      expressServer.replace('app.listen', 'app.use(secure); app.listen'),
    'apps/api/server.test.ts': "import helmet from 'helmet';\nexport const secure = helmet();",
    'apps/web/package.json': '{ "name": "web" }',
    'apps/web/server.ts': expressServer,
    'apps/web/security.ts': "import helmet from 'helmet';\nexport const secure = helmet();",
  });
  const servers = ['apps/api/server.ts', 'apps/web/server.ts', 'apps/public/server.ts'].map((file) =>
    path.join(root, file),
  );
  const sources = ['apps/admin/security.ts', 'apps/api/server.test.ts', 'apps/web/security.ts'];
  const program = ts.createProgram([...servers, ...sources.map((file) => path.join(root, file))], {
    module: ts.ModuleKind.NodeNext,
    moduleResolution: ts.ModuleResolutionKind.NodeNext,
    types: [],
  });
  const reported = servers.map((server) => {
    const sourceFile = program.getSourceFile(server);
    assert.ok(sourceFile, server);
    return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId).length;
  });
  assert.deepEqual(reported, [1, 0, 0]);
});

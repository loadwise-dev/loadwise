import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const ruleId = 'express-missing-compression';

function findings(source: string, extraFiles: Record<string, string> = {}) {
  return lint(source, extraFiles).filter((finding: Finding) => finding.ruleId === ruleId);
}

const servers = {
  nest: "import { NestFactory } from '@nestjs/core';\nconst app = await NestFactory.create({});\nawait app.listen(3000);\n",
  nestFastify:
    "import { NestFactory } from '@nestjs/core';\nimport { FastifyAdapter } from '@nestjs/platform-fastify';\nconst app = await NestFactory.create({}, new FastifyAdapter());\nawait app.listen(3000);\n",
  fastify: "import Fastify from 'fastify';\nconst app = Fastify({ logger: true });\napp.listen({ port: 3000 });\n",
  koa: "import Koa from 'koa';\nconst app = new Koa();\napp.listen(3000);\n",
  hono: "import { serve } from '@hono/node-server';\nimport { Hono } from 'hono';\nconst app = new Hono();\nserve({ fetch: app.fetch, port: 3000 });\n",
};

test('NestJS, Fastify, Koa and Hono on Node servers without compression are reported as contextual', () => {
  const cases: [string, RegExp][] = [
    [servers.nest, /app\.use\(compression\(\)\)/],
    [servers.nestFastify, /@fastify\/compress/],
    [servers.fastify, /@fastify\/compress/],
    [servers.koa, /koa-compress/],
    [servers.hono, /hono\/compress/],
  ];
  for (const [source, advice] of cases) {
    const found = findings(source);
    assert.equal(found.length, 1, source);
    assert.match(found[0].message, advice);
    assert.match(found[0].contextualReason ?? '', /reverse prox/i);
  }
});

test('each framework compression middleware, registered in any project file, silences its server', () => {
  const handled: [string, string][] = [
    [servers.nest, "import compression from 'compression';\nexport default compression;"],
    [servers.fastify, "import compress from '@fastify/compress';\nexport default compress;"],
    [servers.koa, "import compress from 'koa-compress';\nexport default compress;"],
    [servers.hono, "import { compress } from 'hono/compress';\nexport default compress;"],
  ];
  for (const [server, middleware] of handled)
    assert.deepEqual(findings(server, { 'plugins/compress.ts': middleware }), []);
});

test('Hono served by its runtime and a project serve() look-alike stay quiet', () => {
  assert.deepEqual(findings("import { Hono } from 'hono';\nconst app = new Hono();\nexport default app;\n"), []);
  assert.deepEqual(
    findings(
      "import { Hono } from 'hono';\nimport { serve } from './serve.js';\nconst app = new Hono();\nserve({ fetch: app.fetch });\n",
    ),
    [],
  );
});

test('a NestJS microservice listens on a transport, not HTTP, and stays quiet', () => {
  const microservice =
    "import { NestFactory } from '@nestjs/core';\nconst app = await NestFactory.createMicroservice({}, { transport: 1 });\nawait app.listen();\n";
  assert.deepEqual(findings(microservice), []);
});

import assert from 'node:assert/strict';
import test from 'node:test';
import { scanProject } from '../cli/scan-project.js';

const rule = 'express-missing-compression';
const esm = "import express from 'express';";
const route = "app.get('/report', (_req, res) => {\n  res.send('compressible');\n});";

// Each source is one server file. The expected text is what the offered edit adds; null means no edit is offered.
const servers: Record<string, readonly [readonly string[], RegExp | null]> = {
  plain: [[esm, 'const app = express();', route, 'app.listen(0);'], /app\.use\(compression\(\)\);/],
  commented: [
    ["const express = require('express'); // eslint-disable-line", 'const app = express();', 'app.listen(0);'],
    /\/\/ eslint-disable-line\s+const compression = require\('compression'\);/,
  ],
  lateRequire: [
    [
      "const express = require('express');",
      'const app = express();',
      "const routes = require('./routes');",
      "app.use('/', routes);",
      'app.listen(3000);',
    ],
    /require\('compression'\)[\s\S]*app\.use\(compression\(\)\);/,
  ],
  laterBinding: [
    [
      "const express = require('express');",
      'const app = express();',
      "const compression = require('compression');",
      'app.listen(3000);',
    ],
    null,
  ],
  factory: [[esm, 'const app = createApp();', 'app.listen(3000);'], null],
  conditional: [[esm, 'let app;', 'if (process.env.WEB) { app = express(); }', 'app?.listen(3000);'], null],
  inline: [[esm, 'express().listen(3000);'], null],
  parameter: [[esm, 'export function start(app: ReturnType<typeof express>) { app.listen(3000); }'], null],
  destructured: [[esm, 'let app = express();', '[app] = [express()];', route, 'app.listen(3000);'], null],
  destructuredObject: [
    [esm, 'let app = express();', '({ app } = { app: express() });', route, 'app.listen(3000);'],
    null,
  ],
};

test('the compression edit registers the middleware before the routes, and only on an unambiguous app', (context) => {
  // One project per server: compression registered anywhere in a project silences the rule.
  for (const [name, [lines, added]] of Object.entries(servers)) {
    const { findings } = scanProject(context, {
      'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', types: [] }, include: ['*.ts'] }),
      'server.ts': lines.join('\n'),
    });
    const after = findings.find(({ ruleId }) => ruleId === rule)?.fix?.changes.map((change) => change.after);
    if (added) assert.match(after?.join('\n') ?? '', added, name);
    else assert.equal(after, undefined, name);
  }
});

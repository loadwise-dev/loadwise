import assert from 'node:assert/strict';
import test from 'node:test';
import { checkHostingConfig, isHostingConfigFile } from '../../lib/security/files/hosting-config.js';
import { hasInfrastructureFiles, scanProjectFiles } from '../../lib/security/files/index.js';
import { assertLinearTime } from '../shared/linear-time.js';
import { tempProject } from '../shared/temp-project.js';

function rules(file: string, text: string) {
  return checkHostingConfig(file, text).map(({ ruleId, line }) => `${ruleId}:${line}`);
}

test('hosting configuration files are recognised by name', () => {
  for (const file of ['vercel.json', 'apps/web/vercel.json', 'netlify.toml', 'public/_headers', 'dist\\_redirects'])
    assert.ok(isHostingConfigFile(file), file);
  for (const file of ['vercel.json.bak', 'my-vercel.json', 'netlify.yml', 'headers', '_headers.txt'])
    assert.ok(!isHostingConfigFile(file), file);
});

test('vercel.json headers and redirects are checked', () => {
  const text = JSON.stringify(
    {
      headers: [
        {
          source: '/api/(.*)',
          headers: [
            { key: 'Access-Control-Allow-Origin', value: '*' },
            { key: 'Access-Control-Allow-Credentials', value: 'true' },
          ],
        },
        { source: '/(.*)', headers: [{ key: 'X-Frame-Options', value: 'ALLOWALL' }] },
      ],
      redirects: [
        { source: '/out/:target', destination: 'https://:target' },
        { source: '/go/:path*', destination: 'https://:path*' },
        { source: '/docs/:path*', destination: 'https://docs.example.com/:path*' },
        { source: '/s/:sub', destination: 'https://:sub.example.com/' },
        { source: '/p/:port', destination: 'https://example.com::port/' },
        { source: '/old', destination: '/new' },
      ],
    },
    null,
    2,
  );
  assert.deepEqual(rules('vercel.json', text), [
    'config-cors-credentials-any-origin:8',
    'config-unsafe-security-header:21',
    'hosting-redirect-external-wildcard:29',
    'hosting-redirect-external-wildcard:33',
  ]);
  const clean = JSON.stringify({
    headers: [
      { source: '/a', headers: [{ key: 'Access-Control-Allow-Origin', value: '*' }] },
      { source: '/b', headers: [{ key: 'Access-Control-Allow-Credentials', value: 'true' }] },
    ],
    rewrites: [{ source: '/proxy/:host', destination: 'https://api.example.com/:host' }],
  });
  assert.deepEqual(rules('vercel.json', clean), []);
  assert.deepEqual(rules('vercel.json', '{ "redirects": [ // comment\n  { "destination": "https://:x" ]'), [
    'hosting-redirect-external-wildcard:2',
  ]);
  assert.deepEqual(rules('vercel.json', 'not json'), []);
});

test('Netlify redirect comments can contain quotes without changing the status or destination', () => {
  const text = [
    '[[redirects]]',
    'to = "https://:splat" # "target"',
    "status = 302 # it's temporary",
    '[[redirects]]',
    "to = 'https://:host' # 'target'",
    'status = 200 # "rewrite"',
  ].join('\n');
  assert.deepEqual(rules('netlify.toml', text), ['hosting-redirect-external-wildcard:2']);
});

test('Netlify redirect fields cannot leak across unrelated table headers', () => {
  const text = ['[[redirects]]', 'to = "https://:splat"', '[build]', 'status = 200'].join('\n');
  assert.deepEqual(rules('netlify.toml', text), ['hosting-redirect-external-wildcard:2']);
  assert.deepEqual(rules('netlify.toml', '[[redirects]]\n[headers]\nto = "https://:splat"'), []);
});

test('netlify.toml redirects and header values are checked', () => {
  const text = [
    '[build]',
    '  publish = "dist"',
    '[[redirects]]',
    '  from = "/out/*"',
    '  to = "https://:splat"',
    '[[redirects]]',
    '  from = "/proxy/*"',
    '  to = "https://:splat"',
    '  status = 200',
    '[[redirects]]',
    "  from = '/r/:host'",
    "  to = 'https://:host/'",
    '  status = 302',
    '  force = true',
    '[[headers]]',
    '  for = "/*"',
    '  [headers.values]',
    '    Content-Security-Policy = """',
    "      default-src 'self';",
    "      script-src 'self' 'unsafe-eval'",
    '    """',
    '    X-Frame-Options = "DENY"',
    '[[headers]]',
    '  for = "/api/*"',
    '  [headers.values]',
    '    Access-Control-Allow-Origin = "*" # any',
    '    Access-Control-Allow-Credentials = "true"',
  ].join('\n');
  assert.deepEqual(rules('netlify.toml', text), [
    'hosting-redirect-external-wildcard:5',
    'hosting-redirect-external-wildcard:12',
    'config-unsafe-security-header:18',
    'config-cors-credentials-any-origin:26',
  ]);
  const clean = [
    '[[redirects]]',
    '  from = "/blog/*"',
    '  to = "https://blog.example.com/:splat"',
    '[[headers]]',
    '  for = "/*"',
    '  [headers.values]',
    '    Access-Control-Allow-Origin = "*"',
    '[[headers]]',
    '  [headers.values]',
    '    Access-Control-Allow-Credentials = "true"',
  ].join('\n');
  assert.deepEqual(rules('netlify.toml', clean), []);
});

test('_headers and _redirects files are checked', () => {
  const headers = [
    '# comment',
    '/api/*',
    '  Access-Control-Allow-Origin: *',
    '  Access-Control-Allow-Credentials: true',
    '/*',
    '  X-Frame-Options: ALLOWALL',
    '/public/*',
    '  Access-Control-Allow-Origin: *',
  ].join('\n');
  assert.deepEqual(rules('public/_headers', headers), [
    'config-cors-credentials-any-origin:3',
    'config-unsafe-security-header:6',
  ]);
  const redirects = [
    '# from to status',
    '/out/*    https://:splat    302',
    '/go/:host https://:host',
    '/proxy/*  https://:splat    200',
    '/blog/*   https://blog.example.com/:splat 301!',
    '/store id=:id  /items/:id  301',
    '/sub/:s   https://:s.example.com 301',
    '/forward/* id=:id https://:splat/?ref=1 302',
    '/proxy/* https://:splat/?ref=1 200',
  ].join('\n');
  assert.deepEqual(rules('_redirects', redirects), [
    'hosting-redirect-external-wildcard:2',
    'hosting-redirect-external-wildcard:3',
    'hosting-redirect-external-wildcard:8',
  ]);
});

test('large adversarial hosting files are scanned in linear time', () => {
  assertLinearTime((scale) => checkHostingConfig('vercel.json', '['.repeat(200_000 * scale)));
  assertLinearTime((scale) =>
    checkHostingConfig('netlify.toml', '[[headers]]\n[headers.values]\nA = """' + ' x'.repeat(200_000 * scale)),
  );
  assertLinearTime((scale) => checkHostingConfig('_redirects', '/a https://' + ':a'.repeat(200_000 * scale)));
  assertLinearTime((scale) => checkHostingConfig('_headers', '/a\n' + '  A: '.repeat(200_000 * scale)));
});

test('the project scan reads hosting files', (context) => {
  const root = tempProject(context, { _redirects: '/out/* https://:splat 302\n' });
  assert.equal(hasInfrastructureFiles(root), true);
  const finding = scanProjectFiles([root]).findings.find(
    ({ ruleId }) => ruleId === 'hosting-redirect-external-wildcard',
  );
  assert.equal(finding?.line, 1);
});

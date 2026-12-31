import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import { packagePath } from '../../lib/shared/package-root.js';

test('source and infrastructure files match the startup glob of the extension regardless of suffix case', async () => {
  const extension: unknown = await import(pathToFileURL(packagePath('editor/startup-inputs.js')).href);
  assert.ok(
    typeof extension === 'object' &&
      extension !== null &&
      'inputGlob' in extension &&
      typeof extension.inputGlob === 'string',
  );
  for (const file of [
    'src/app.TS',
    'src/app.CPP',
    'service/APP.PY',
    'index.HTML.JINJA',
    'deploy/service.YAML',
    '.ENV.production',
    'deploy/DOCKERFILE',
    'deploy/main.TF',
    'Jenkinsfile',
    'Jenkinsfile.release',
    'service.jenkinsfile',
    'vercel.json',
    'netlify.toml',
    'public/_headers',
    'public/_redirects',
    'public/.htaccess',
    'nginx.prod.conf.template',
    'httpd.conf',
    'apache2.conf',
    'sites-enabled/api.conf',
    'etc/nginx/projects/site.conf.template',
  ]) {
    assert.ok(path.posix.matchesGlob(file, extension.inputGlob), file);
  }
});

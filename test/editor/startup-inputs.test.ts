import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import { markupSuffixes } from '../../lib/shared/frontend-detect.js';
import { classifyChange, ignoredFolders, sourceSuffixes, watchedGlobs } from '../../lib/editor/workspace-files.js';
import { packagePath } from '../../lib/shared/package-root.js';

test('the extension starts for the inputs the server scans and skips the folders its probe skips', async () => {
  const extension: unknown = await import(pathToFileURL(packagePath('editor/startup-inputs.js')).href);
  assert.ok(typeof extension === 'object' && extension !== null);
  assert.ok('sourceSuffixes' in extension && typeof extension.sourceSuffixes === 'string');
  assert.ok('ignoredFolders' in extension && typeof extension.ignoredFolders === 'string');
  // The server watches SQL files as configuration rather than source, but they are still inputs.
  const scanned = new Set([...sourceSuffixes, ...markupSuffixes, 'sql']);
  assert.deepEqual(extension.sourceSuffixes.split(' ').toSorted(), [...scanned].toSorted());
  assert.deepEqual(extension.ignoredFolders.split(' ').toSorted(), [...ignoredFolders].toSorted());
});

test('source and infrastructure files trigger discovery and subsequent rescans regardless of suffix case', async () => {
  const extension: unknown = await import(pathToFileURL(packagePath('editor/startup-inputs.js')).href);
  assert.ok(
    typeof extension === 'object' &&
      extension !== null &&
      'inputGlob' in extension &&
      typeof extension.inputGlob === 'string',
  );
  const root = path.resolve('workspace');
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
    assert.ok(
      watchedGlobs.some((glob) => path.posix.matchesGlob(file, glob)),
      file,
    );
    for (const deleted of [false, true]) {
      assert.equal(classifyChange(root, path.join(root, file), '', deleted), 'source', file);
    }
  }
});

import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { ignoredFolders, ignoredInputGlob, inputGlob, sourceSuffixes } from '../startup-inputs.js';

// TestExtensionStartsForTheInputsTheServerScans pins these lists to the server's own constants.
test('the startup globs cover every listed suffix in any letter case and skip every ignored folder', () => {
  for (const suffix of sourceSuffixes.split(' ')) {
    for (const filename of ['app.' + suffix, 'APP.' + suffix.toUpperCase()]) {
      assert.ok(path.matchesGlob('src/' + filename, inputGlob), filename);
    }
  }
  assert.ok(!path.matchesGlob('src/notes.md', inputGlob));
  for (const folder of ignoredFolders.split(' ')) {
    assert.ok(path.matchesGlob(folder + '/pkg/app.ts', ignoredInputGlob), folder);
  }
  assert.ok(!path.matchesGlob('src/app.ts', ignoredInputGlob));
});

test('startup excludes build outputs relative to each workspace root and keeps nested source visible', () => {
  for (const name of ['build', 'coverage', 'dist', 'target', 'vendor']) {
    const filename = `packages/site/${name}/view.tsx`;
    assert.ok(path.matchesGlob(filename, inputGlob), filename);
    assert.ok(!path.matchesGlob(filename, ignoredInputGlob), filename);
    const inNestedRoot = path.relative('packages/site', filename);
    assert.ok(path.matchesGlob(inNestedRoot, ignoredInputGlob), inNestedRoot);
  }
  for (const name of ['.git', 'node_modules', '.next', '.nuxt', '.venv', 'venv', '__pycache__']) {
    assert.ok(path.matchesGlob(`src/${name}/library/main.go`, ignoredInputGlob), name);
  }
});

test('standalone infrastructure files recognized by Security can start the server', () => {
  for (const filename of [
    'deploy/main.tf',
    'Jenkinsfile.release',
    'builds/service.jenkinsfile',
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
    assert.ok(path.matchesGlob(filename, inputGlob), filename);
  }
  assert.ok(!path.matchesGlob('notes/random.conf', inputGlob));
});

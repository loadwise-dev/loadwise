// The bounded read the framework SEO rules use for project files: regular files only, followed through a link.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { readBoundedSource } from '../../../lib/shared/system/component-source.js';

test('reads a bounded regular project file and rejects anything that is not one', (context) => {
  const directory = tempDirectory(context, 'loadwise-component-source-');
  const file = path.join(directory, 'page.vue');
  fs.writeFileSync(file, '<template><h1>Hi</h1></template>\n');
  assert.equal(readBoundedSource(file, 'Vue'), '<template><h1>Hi</h1></template>\n');
  assert.throws(() => readBoundedSource(directory, 'Vue'), /not a regular file/);
  assert.throws(() => readBoundedSource(path.join(directory, 'missing.vue'), 'Vue'), /ENOENT/);
});

test('a link to a regular project file reads like the file itself', (context) => {
  const directory = tempDirectory(context, 'loadwise-component-source-link-');
  const file = path.join(directory, 'real.vue');
  fs.writeFileSync(file, '<script>const page = 1;</script>\n');
  const link = path.join(directory, 'linked.vue');
  try {
    fs.symlinkSync(file, link, 'file');
  } catch {
    context.skip('this machine does not allow creating a file link');
    return;
  }
  assert.equal(readBoundedSource(link, 'Vue'), '<script>const page = 1;</script>\n');
});

test('a link to a folder is rejected before it is opened', (context) => {
  const directory = tempDirectory(context, 'loadwise-component-source-folder-');
  const folder = path.join(directory, 'folder');
  fs.mkdirSync(folder);
  const link = path.join(directory, 'folder-link');
  try {
    fs.symlinkSync(folder, link, process.platform === 'win32' ? 'junction' : 'dir');
  } catch {
    context.skip('this machine does not allow creating a directory link');
    return;
  }
  assert.throws(() => readBoundedSource(link, 'Vue'), /not a regular file/);
});

test('a failed native path lookup falls back to the portable reader', (context) => {
  const directory = tempDirectory(context, 'loadwise-bounded-fallback-');
  const filename = path.join(directory, 'page.vue');
  fs.writeFileSync(filename, '<template>Hello</template>');
  const link = path.join(directory, 'link.vue');
  let input = link;
  try {
    fs.symlinkSync(filename, link, 'file');
  } catch {
    // Checking the portable call still detects a broken fallback on hosts without symlink privileges.
    input = filename;
  }
  const lookup = context.mock.method(fs.realpathSync, 'native', () => {
    throw Object.assign(new Error('Native path resolution is unavailable'), { code: 'ENOSYS' });
  });
  const portable = context.mock.method(fs, 'realpathSync');
  assert.equal(readBoundedSource(input, 'Vue'), '<template>Hello</template>');
  assert.equal(lookup.mock.callCount(), 1);
  assert.equal(portable.mock.callCount(), 1);
  assert.equal(portable.mock.calls[0].arguments[0], input);
});

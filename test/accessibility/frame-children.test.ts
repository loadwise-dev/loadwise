import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { knownProvider } from '../../lib/accessibility/frame-child-packages.js';
import { proveFrameChildForwarding } from '../../lib/accessibility/frame-children.js';
import { walkNodes } from '../../lib/reliability/walk.js';
import { withProgram } from '../performance/helpers.js';

const entry = ['import { Wrapper } from "./wrapper";', 'export const view = <Wrapper public><iframe /></Wrapper>;'];

function forwarding(wrapper: string, extras: Record<string, string> = {}): boolean {
  return withProgram(
    '',
    { 'entry.tsx': entry.join('\n'), 'wrapper.tsx': wrapper, ...extras },
    (program) => {
      const source = program.getSourceFiles?.().find(({ fileName }) => fileName.endsWith('/entry.tsx'));
      assert.ok(source);
      let opening: ts.JsxOpeningElement | undefined;
      walkNodes(source, (node) => {
        if (ts.isJsxOpeningElement(node) && node.tagName.getText() === 'Wrapper') opening = node;
      });
      assert.ok(opening);
      return proveFrameChildForwarding(opening, program);
    },
    { jsx: ts.JsxEmit.Preserve, module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler },
  );
}

test('proves forwarding through imported functions, props rest, and a normal error boundary', () => {
  assert.equal(
    forwarding(
      [
        'import { Boundary } from "./boundary";',
        'export function Wrapper(props) { return props.public ? <Public {...props} /> : null; }',
        'const Public = ({ ignored = false, ...forwarded }) => <Boundary><Main {...forwarded} /></Boundary>;',
        'function Main(props) { return <main>{props.children}</main>; }',
      ].join('\n'),
      {
        'boundary.tsx': [
          'import React from "react";',
          'export class Boundary extends React.Component {',
          'constructor(props) { super(props); this.state = { error: null }; }',
          'render() { if (this.state.error) return <p>Failed</p>; return this.props.children; }',
          '}',
        ].join('\n'),
      },
    ),
    true,
  );
});

test('preserves the same child in both arms of a dynamic branch', () => {
  assert.equal(
    forwarding('export const Wrapper = ({ children }) => state ? <section>{children}</section> : <>{children}</>;'),
    true,
  );
});

test('recognizes only the exact unpatched external provider binding', (context) => {
  const root = fs.mkdtempSync(path.join(fs.realpathSync.native(os.tmpdir()), 'loadwise-iframe-provider-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const manifest = path.join(root, 'package.json');
  const lockfile = path.join(root, 'yarn.lock');
  const file = path.join(root, 'Wrapper.tsx');
  const exactManifest = JSON.stringify({ dependencies: { kbar: '0.1.0-beta.36' } });
  const exactLock = [
    '"kbar@npm:0.1.0-beta.36":',
    '  version: 0.1.0-beta.36',
    '  resolution: "kbar@npm:0.1.0-beta.36"',
  ].join('\n');
  fs.writeFileSync(
    file,
    'import { KBarProvider } from "kbar"; const content = <KBarProvider><iframe /></KBarProvider>;',
  );
  const prove = (): boolean => {
    const options = { jsx: ts.JsxEmit.Preserve, noLib: true, types: [] };
    const program = ts.createProgram([file], options, ts.createCompilerHost(options, true));
    const source = program.getSourceFile(file);
    assert.ok(source);
    let proven = false;
    walkNodes(source, (node) => {
      if (ts.isJsxOpeningElement(node) && ts.isIdentifier(node.tagName) && node.tagName.text === 'KBarProvider')
        proven = proveFrameChildForwarding(node, program, knownProvider(program));
    });
    return proven;
  };
  fs.writeFileSync(manifest, exactManifest);
  fs.writeFileSync(lockfile, exactLock);
  assert.equal(prove(), true);
  const imported = fs.readFileSync(file, 'utf8');
  fs.writeFileSync(
    file,
    imported.replace('import { KBarProvider } from "kbar";', 'const { KBarProvider } = require("kbar");'),
  );
  assert.equal(prove(), false);
  fs.writeFileSync(file, imported);
  const installed = path.join(root, 'node_modules', 'kbar');
  fs.mkdirSync(installed, { recursive: true });
  fs.writeFileSync(path.join(installed, 'index.d.ts'), 'export declare const KBarProvider: unknown;');
  const installedManifest = path.join(installed, 'package.json');
  fs.writeFileSync(installedManifest, JSON.stringify({ name: 'kbar', version: '0.1.0-beta.36', types: 'index.d.ts' }));
  assert.equal(prove(), true);
  fs.writeFileSync(installedManifest, JSON.stringify({ name: 'kbar', version: '0.1.0-beta.35', types: 'index.d.ts' }));
  assert.equal(prove(), false);
  fs.writeFileSync(installedManifest, JSON.stringify({ name: 'kbar', version: '0.1.0-beta.36', types: 'index.d.ts' }));
  fs.writeFileSync(lockfile, exactLock + '\n"patch:kbar@npm:0.1.0-beta.36":\n');
  assert.equal(prove(), false);
  fs.writeFileSync(lockfile, exactLock);
  fs.writeFileSync(manifest, exactManifest.replace('0.1.0-beta.36', '^0.1.0-beta.36'));
  assert.equal(prove(), false);
});

test('cannot prove deferred, discarded, hidden, or potentially rewritten children', () => {
  for (const wrapper of [
    'export const Wrapper = ({ children }) => state ? <section>{children}</section> : null;',
    'export const Wrapper = ({ children }) => <External>{children}</External>;',
    'export const Wrapper = ({ children }) => <section aria-hidden="true">{children}</section>;',
    'export const Wrapper = (props) => { mutate(props); return <div>{props.children}</div>; };',
    'export const Wrapper = (props) => { props.children = null; return <div>{props.children}</div>; };',
    'export const Wrapper = ({ children }) => { mutate(children); return <div>{children}</div>; };',
    'export const Wrapper = ({ blocked = false, children }) => { blocked = true; return blocked ? null : <main>{children}</main>; };',
    'export function Wrapper({ hidden, children }) { return hidden ? null : <main>{children}</main>; } Wrapper.defaultProps = { hidden: true };',
    'export const Wrapper = (props) => <main {...props}> </main>;',
  ])
    assert.equal(forwarding(wrapper), false, wrapper);
});

// Go's internal import rule follows the package path. Make the pinned compiler's internal tree
// a private dependency of the engine without changing its checkout or exporting its internals.
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { listFiles } from './common.mjs';

const compilerModule = 'github.com/loadwise-dev/loadwise/engine/internal/tsgo';
const rootFiles = ['go.mod', 'go.sum', 'LICENSE', 'NOTICE.txt'];
const inventoryName = '.loadwise-compiler.json';
const generatedNodes = 'ast/ast_generated.go';

// NodeFactory keeps one generic core.Arena per node type. Go compiles a generic type again in every package that can
// reach it, with the method wrappers of its type argument, so each package that used ast.Node grew by 32 MB. A plain
// type per node type allocates the same way and is compiled once.
export function withPlainNodePools(text) {
  const nodeTypes = new Set();
  const rewritten = text.replaceAll(/\bcore\.Arena\[(\w+)\]/g, (_, nodeType) => {
    nodeTypes.add(nodeType);
    return 'poolOf' + nodeType;
  });
  if (!nodeTypes.size)
    throw new Error(generatedNodes + ' has no core.Arena node pools. Check the upstream NodeFactory layout.');
  return rewritten + [...nodeTypes].map(plainNodePool).join('');
}

const plainNodePool = (nodeType) => `
type poolOf${nodeType} struct{ data []${nodeType} }

func (pool *poolOf${nodeType}) New() *${nodeType} {
	if len(pool.data) == cap(pool.data) {
		// The compiler turns this into a single allocation, rounded up to a full size class like slices.Grow.
		pool.data = append([]${nodeType}(nil), make([]${nodeType}, min(max(len(pool.data), 1)*2, 256))...)[:0]
	}
	index := len(pool.data)
	pool.data = pool.data[:index+1]
	return &pool.data[index]
}
`;

export function compilerFiles(source) {
  const modules = fs.readFileSync(path.join(source, 'go.mod'), 'utf8');
  const declaration = /^module[ \t]+(\S+)/m.exec(modules);
  if (!declaration) throw new Error('Missing module path in the pinned compiler go.mod');
  const importPrefix = '"' + declaration[1] + '/internal/';
  const internal = path.join(source, 'internal');
  const names = listFiles(internal);
  if (!names.length) throw new Error('Missing compiler internal packages');
  const files = new Map(rootFiles.map((name) => [name, fs.readFileSync(path.join(source, name))]));
  const rewriteSource = (name, text) => {
    const imported = text.replaceAll(importPrefix, '"' + compilerModule + '/');
    return name === generatedNodes ? withPlainNodePools(imported) : imported;
  };
  files.set('go.mod', Buffer.from(modules.replace(declaration[0], 'module ' + compilerModule)));
  for (const name of names) {
    if (files.has(name) || name === inventoryName) throw new Error('Duplicate compiler file: ' + name);
    const bytes = fs.readFileSync(path.join(internal, name));
    files.set(name, name.endsWith('.go') ? Buffer.from(rewriteSource(name, bytes.toString('utf8'))) : bytes);
  }
  return files;
}

// Bind the actual patched bytes to the pin, even when the checkout's stamp is still current.
export function compilerDigest(files) {
  const hash = createHash('sha256');
  for (const [name, bytes] of files) hash.update(name + '\0' + bytes.length + '\0').update(bytes);
  return hash.digest('hex');
}

// Only files from a previous generation may be removed when the compiler pin changes.
export function prepareCompilerModule(source, target, expectedDigest, checkOnly = false) {
  const files = compilerFiles(source);
  const digest = compilerDigest(files);
  if (digest !== expectedDigest)
    throw new Error(
      'Generated compiler SHA-256 is ' + digest + '. Verify the checkout, overlays and compilerSha256 pin.',
    );
  const existing = listFiles(target);
  const inventory = path.join(target, inventoryName);
  const previous = new Set(fs.existsSync(inventory) ? JSON.parse(fs.readFileSync(inventory, 'utf8')) : []);
  if (existing.length && !previous.size) throw new Error('Unrecognized directory for the generated compiler module.');
  const obsolete = existing.filter((name) => name !== inventoryName && !files.has(name));
  for (const name of obsolete) {
    if (!previous.has(name)) throw new Error('Unexpected file in the generated compiler module: ' + name);
  }
  if (checkOnly && obsolete.length) return false;
  for (const name of obsolete) fs.unlinkSync(path.join(target, name));

  // Record ownership first so an interrupted initial build can finish on the next run.
  const manifest = Buffer.from(JSON.stringify([...files.keys()]) + '\n');
  for (const [name, bytes] of [[inventoryName, manifest], ...files]) {
    const destination = path.join(target, name);
    if (fs.existsSync(destination) && bytes.equals(fs.readFileSync(destination))) continue;
    if (checkOnly) return false;
    fs.mkdirSync(path.dirname(destination), { recursive: true });
    fs.writeFileSync(destination, bytes);
  }
  return true;
}

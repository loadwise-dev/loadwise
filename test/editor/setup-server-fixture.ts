import { packageManifest } from '../../lib/shared/package-root.js';

const manifest = { name: packageManifest.name, version: packageManifest.version };
const engine = process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine';

// Stand in for npm's staged install without running npm or a language server.
export const installEditorServerFixture = `
const fs = require('node:fs');
const path = require('node:path');
const stage = process.argv[process.argv.indexOf('--prefix') + 1];
const root = path.join(stage, 'node_modules', 'loadwise');
fs.mkdirSync(path.join(root, 'dist/bin'), { recursive: true });
fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify(${JSON.stringify(manifest)}));
fs.writeFileSync(path.join(root, 'dist/bin/loadwise.js'), 'ready');
fs.writeFileSync(path.join(root, 'dist/bin/go-check.js'), 'ready');
fs.mkdirSync(path.join(root, 'engine/bin'), { recursive: true });
fs.writeFileSync(path.join(root, 'engine/bin', '${engine}'), 'build', { mode: 0o755 });
`;

import fs from 'node:fs';
import path from 'node:path';
import { writeResolvedFileAtomic } from '../shared/system/atomic-write.js';
import { editorDataDirectory, ensureEditorServer } from './setup-server.js';
import { toPosixPath } from '../shared/system/posix-path.js';

const languageExtensions: Record<string, string[]> = {
  javascript: ['js', 'mjs', 'cjs'],
  javascriptreact: ['jsx'],
  typescript: ['ts', 'mts', 'cts'],
  typescriptreact: ['tsx'],
  html: ['html', 'htm'],
  vue: ['vue'],
  svelte: ['svelte'],
  astro: ['astro'],
  sql: ['sql'],
  prisma: ['prisma'],
  yaml: ['yaml', 'yml'],
  python: ['py'],
  go: ['go'],
  java: ['java'],
  csharp: ['cs'],
  rust: ['rs'],
  ruby: ['rb'],
  php: ['php'],
  kotlin: ['kt', 'kts'],
  c: ['c', 'h'],
  cpp: ['cc', 'cpp', 'cxx', 'hh', 'hpp', 'hxx'],
};

// LSP4IJ accepts a command line, and starts it directly. Quote paths for IntelliJ's argument parser.
function quotePath(filename: string): string {
  const portable = toPosixPath(filename);
  return '"' + portable.replaceAll('"', '\\"') + '"';
}

export function writeJetBrainsTemplate(directory: string, node: string, cli: string): void {
  const template = {
    id: 'loadwise',
    name: 'Loadwise',
    programArgs: { default: `${quotePath(node)} ${quotePath(cli)} lsp --stdio` },
    fileTypeMappings: [
      ...Object.entries(languageExtensions).map(([languageId, extensions]) => ({
        fileType: { patterns: extensions.map((extension) => '*.' + extension) },
        languageId,
      })),
      {
        fileType: { patterns: ['Dockerfile', 'Dockerfile.*', '*.dockerfile', 'dockerfile'] },
        languageId: 'dockerfile',
      },
    ],
  };
  fs.mkdirSync(directory, { recursive: true });
  writeResolvedFileAtomic(path.join(directory, 'template.json'), JSON.stringify(template, null, 2) + '\n');
}

export async function setupJetBrains(): Promise<string> {
  const { command, args } = await ensureEditorServer();
  const directory = path.join(editorDataDirectory(), 'jetbrains', 'loadwise');
  writeJetBrainsTemplate(directory, command, args[0]);
  return [
    'Install the LSP4IJ plugin from Settings > Plugins in your JetBrains IDE.',
    'In the LSP4IJ language server settings, choose +, then Template > Import from custom template.',
    'Select this folder and confirm the Loadwise server:',
    directory,
    'Open a supported source file and check the Loadwise server in the LSP Consoles tool window.',
  ].join('\n');
}

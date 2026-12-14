import { createResolver } from '../cli/inputs.js';
import type { CompilerOptions, SourceFile } from 'typescript';

const optionsBySource = new WeakMap<SourceFile, CompilerOptions>();

// Use the same nearest config and extends resolution as the scan.
export function projectOptions(sourceFile: SourceFile, root: string | undefined): CompilerOptions {
  if (!root) return {};
  const cached = optionsBySource.get(sourceFile);
  if (cached) return cached;
  const { fileName } = sourceFile;
  const options = createResolver(root, [fileName]).optionsFor(fileName) ?? {};
  optionsBySource.set(sourceFile, options);
  return options;
}

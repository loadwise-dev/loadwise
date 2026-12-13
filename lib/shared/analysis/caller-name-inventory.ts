import type { SourceFile } from 'typescript';

// `name(`, `name<T>(` and the optional call `name?.(`.
// Start once per word, keeping any leading digits outside the captured name.
const CALL_NAME = /(?<![\w$])\d*([A-Za-z_$][\w$]*)(?=\s*(?:\?\.\s*)?[(<])/g;
let callNamesByFile: Map<string, { text: string; names: ReadonlySet<string> }> | undefined;

export function withCallNameInventory<Result>(scan: () => Result): Result {
  const previous = callNamesByFile;
  callNamesByFile = new Map();
  try {
    return scan();
  } finally {
    callNamesByFile = previous;
  }
}

// A text scan, so a sibling file can be matched without parsing it.
export function callerNames(source: Pick<SourceFile, 'fileName' | 'text'>): ReadonlySet<string> {
  const known = callNamesByFile?.get(source.fileName);
  // Only the text matches are shared. AST and type resolution still belong to each program.
  if (known?.text === source.text) return known.names;
  const names = new Set<string>();
  for (const match of source.text.matchAll(CALL_NAME)) names.add(match[1]);
  callNamesByFile?.set(source.fileName, { text: source.text, names });
  return names;
}

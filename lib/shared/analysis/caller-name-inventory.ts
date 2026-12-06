import type { SourceFile } from 'typescript';

// `name(`, `name<T>(` and the optional call `name?.(`.
const CALL_NAME = /([A-Za-z_$][\w$]*)(?=\s*(?:\?\.\s*)?[(<])/g;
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

export function callerNames(source: SourceFile): ReadonlySet<string> {
  const known = callNamesByFile?.get(source.fileName);
  // Only the text matches are shared. AST and type resolution still belong to each program.
  if (known?.text === source.text) return known.names;
  const names = new Set(source.text.match(CALL_NAME));
  callNamesByFile?.set(source.fileName, { text: source.text, names });
  return names;
}

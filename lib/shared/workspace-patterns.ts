// Workspace globs declared by a manifest, a lerna.json or a pnpm-workspace.yaml, read without a YAML parser.

function isPlainWorkspaceGlob(pattern: string): boolean {
  // YAML permits compact mappings as flow entries and resolves unquoted base-prefixed integers.
  if (/(?:^\?(?:[ \t]|$)|:(?:[ \t]|$))/.test(pattern) || /^(?:0o[0-7]+|0x[0-9a-fA-F]+)$/.test(pattern)) return false;
  return !/^(?:[!&*]|[-+]?(?:\.\d+|\d+(?:\.\d*)?)(?:e[-+]?\d+)?$|true$|false$|null$|~$)/i.test(pattern);
}

function quotedWorkspacePattern(value: string): string | undefined {
  if (value.startsWith("'")) return value.slice(1, -1).replaceAll("''", "'");
  try {
    return JSON.parse(value);
  } catch {
    return undefined;
  }
}

function pnpmFlowPatterns(text: string, filename: string): string[] {
  const patterns: string[] = [];
  const separator = /(?:\s|#[^\r\n]*(?:\r?\n|$))*/y;
  // In a plain entry, a hash only starts a comment after whitespace.
  const value = /"(?:[^"\\\r\n]|\\.)*"|'(?:[^'\r\n]|'')*'|((?:[^\s,[\]{}"'#]#*|[ \t])+)/y;
  let offset = 1;
  while (offset < text.length) {
    separator.lastIndex = offset;
    separator.exec(text);
    offset = separator.lastIndex;
    if (/^\][ \t]*(?:#[^\r\n]*)?(?:\r?\n|$)/.test(text.slice(offset))) return patterns;
    value.lastIndex = offset;
    const match = value.exec(text);
    if (!match) break;
    const plain = match[1];
    const pattern = plain === undefined ? quotedWorkspacePattern(match[0]) : plain.trim();
    if (!pattern?.trim() || (plain !== undefined && !isPlainWorkspaceGlob(pattern))) break;
    patterns.push(pattern);
    separator.lastIndex = value.lastIndex;
    separator.exec(text);
    offset = separator.lastIndex;
    if (text[offset] === ',') offset++;
    else if (text[offset] !== ']') break;
  }
  throw new Error(`Invalid packages flow sequence in ${filename}. Use a list of non-empty workspace globs.`);
}

function pnpmBlockPattern(value: string, filename: string): string {
  if (!/^['"]/.test(value)) {
    const comment = value.search(/\s#/);
    const pattern = comment < 0 ? value : value.slice(0, comment).trimEnd();
    if (!isPlainWorkspaceGlob(pattern)) throw new Error('Invalid unquoted workspace glob in ' + filename);
    return pattern;
  }
  const quoted = /^(?:"(?:[^"\\]|\\.)*"|'(?:[^']|'')*')(?=\s*(?:#|$))/.exec(value);
  const pattern = quoted && quotedWorkspacePattern(quoted[0]);
  if (!pattern?.trim()) throw new Error('Invalid quoted workspace glob in ' + filename);
  return pattern;
}

// Read only the top-level packages list, which may use either sequence layout.
function pnpmPatterns(text: string, filename: string): string[] {
  const flow =
    /^(?:packages|'packages'|"packages")[ \t]*:[ \t]*(?:(?:#[^\r\n]*)?\r?\n(?:[ \t]*(?:#[^\r\n]*)?\r?\n)*[ \t]+)?(?=\[)/m.exec(
      text,
    );
  if (flow) return pnpmFlowPatterns(text.slice(flow.index + flow[0].length), filename);
  const unsupported = `Unsupported packages list in ${filename}. Put each workspace glob on its own "- pattern" line under "packages:".`;
  const patterns: string[] = [];
  let inPackages = false;
  for (const line of text.split(/\r?\n/)) {
    const content = line.trimEnd();
    if (!content.trim() || content.trim().startsWith('#')) continue;
    const item = inPackages && /^\s*-\s+(\S.*)$/.exec(content);
    if (item && !item[1].startsWith('#')) {
      patterns.push(pnpmBlockPattern(item[1], filename));
    } else if (inPackages && /^(?:\s|-(?:\s|$))/.test(content)) {
      throw new Error(unsupported);
    } else if (/^\S/.test(content)) {
      inPackages = /^(?:packages|'packages'|"packages")\s*:(?:\s+#.*)?$/.test(content);
      if (!inPackages && /^(?:packages|'packages'|"packages")\s*:/.test(content)) throw new Error(unsupported);
    }
  }
  return patterns;
}

function isPatternList(value: unknown): value is string[] {
  return Array.isArray(value) && value.every((pattern) => typeof pattern === 'string' && pattern.trim());
}

function patternList(patterns: unknown, field: string, filename: string): string[] {
  if (!isPatternList(patterns)) {
    throw new Error(`${field} in ${filename} must be an array of non-empty strings.`);
  }
  return patterns;
}

export { patternList, pnpmPatterns };

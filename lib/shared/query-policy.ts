function rejectDuplicateKeys(contents: string, label = 'query policy key') {
  // JSON.parse already checked syntax. Walk only strings and object boundaries
  // because it otherwise silently discards the first declaration of a scope.
  const objects: Set<string>[] = [];
  for (const token of contents.matchAll(/("(?:\\.|[^"\\])*")\s*(:)?|[{}]/g)) {
    if (token[0] === '{') objects.push(new Set());
    else if (token[0] === '}') objects.pop();
    else if (token[2]) {
      const names = objects.at(-1);
      if (!names) continue;
      const key: string = JSON.parse(token[1]);
      if (names.has(key)) throw new TypeError(`Duplicate ${label} at character ${(token.index ?? 0) + 1}.`);
      names.add(key);
    }
  }
}

export { rejectDuplicateKeys };

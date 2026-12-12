export function withoutPrismaComment(line: string): string {
  const start = line.indexOf('//');
  return start === -1 ? line : line.slice(0, start);
}

export function prismaField(line: string) {
  const code = withoutPrismaComment(line);
  const field = /^\s*(\w+)\s+(\w+)(\[\])?\??/.exec(code);
  if (!field) return;
  return { name: field[1], type: field[2], list: Boolean(field[3]), attributes: code.slice(field[0].length) };
}

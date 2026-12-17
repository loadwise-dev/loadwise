// Code-unit order: localeCompare depends on the machine's locale and ICU data, so two machines would sort the same
// names differently.
export function compareText(left: string, right: string): number {
  if (left === right) return 0;
  return left < right ? -1 : 1;
}

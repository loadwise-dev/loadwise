/** A tsconfig.json body written next to the fixture files. */
export interface FixtureTsconfig {
  compilerOptions?: Record<string, string | number | boolean | readonly string[] | Record<string, readonly string[]>>;
  include?: readonly string[];
  files?: readonly string[];
  [option: string]: unknown;
}

import ts from 'typescript';
import type { CompilerOptions, SourceFile } from 'typescript';

// Explicit per-file factories can keep imports live even with an automatic JSX runtime.
export function jsxFactoryNames(sourceFile: SourceFile, options: CompilerOptions, hasFragment: boolean): Set<string> {
  const header = sourceFile.text.slice(0, sourceFile.getStart(sourceFile));
  const names = new Set<string>();
  const automatic = options.jsx === ts.JsxEmit.ReactJSX || options.jsx === ts.JsxEmit.ReactJSXDev;
  const classic = !automatic || /@jsxRuntime\s+classic/i.test(header);
  const factory =
    /@jsx\s+([\w$]+)/i.exec(header)?.[1] ?? (classic ? (options.jsxFactory?.split('.')[0] ?? 'React') : undefined);
  if (factory) names.add(factory);
  if (hasFragment) {
    const fragment =
      /@jsxFrag\s+([\w$]+)/i.exec(header)?.[1] ?? (classic ? options.jsxFragmentFactory?.split('.')[0] : undefined);
    if (fragment) names.add(fragment);
  }
  return names;
}

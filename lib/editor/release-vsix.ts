import { isRecord } from '../shared/system/is-record.js';

export function currentTarget(architecture: string = process.arch): string {
  if (!['win32', 'darwin', 'linux'].includes(process.platform) || !['x64', 'arm64'].includes(architecture))
    throw new Error(`No official Loadwise editor package for ${process.platform}-${architecture}.`);
  if (process.platform === 'linux') {
    const report = process.report.getReport();
    if (!(isRecord(report) && isRecord(report.header) && report.header.glibcVersionRuntime))
      throw new Error('The official Linux editor package requires glibc.');
  }
  return `${process.platform}-${architecture}`;
}

export function vsixFilename(version: string, target = currentTarget()): string {
  return `loadwise-${version}-${target}.vsix`;
}

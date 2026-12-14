import { createHash } from 'node:crypto';
import { open, rm } from 'node:fs/promises';
import { isRecord } from '../shared/system/is-record.js';

const repository = 'loadwise-dev/loadwise';
const metadataTimeoutMs = 30_000;
const downloadTimeoutMs = 300_000;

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

function rateLimitGuidance(headers: Headers): string {
  const retryAfter = headers.get('retry-after') ?? '';
  if (/^\d+$/.test(retryAfter) && Number.isSafeInteger(Number(retryAfter)))
    return `Retry the same setup command in ${Number(retryAfter)} seconds.`;
  const reset = headers.get('x-ratelimit-reset') ?? '';
  const retryTime = Date.parse(retryAfter);
  const resetTime = /^\d+$/.test(reset) ? Number(reset) * 1000 : Number.NaN;
  const retryDate = new Date(Number.isFinite(retryTime) ? retryTime : resetTime);
  return Number.isFinite(retryDate.getTime())
    ? `Retry the same setup command after ${retryDate.toUTCString()}.`
    : 'Retry the same setup command after the rate limit resets.';
}

function isRateLimited({ status, headers }: Response): boolean {
  return (
    status === 429 || (status === 403 && (headers.get('x-ratelimit-remaining') === '0' || headers.has('retry-after')))
  );
}

export async function downloadVsix(
  destination: string,
  version: string,
  target: string,
  request = fetch,
): Promise<void> {
  const tag = 'v' + version;
  const filename = vsixFilename(version, target);
  const releasePage = `https://github.com/${repository}/releases/tag/${encodeURIComponent(tag)}`;
  const release = await request(`https://api.github.com/repos/${repository}/releases/tags/${encodeURIComponent(tag)}`, {
    headers: { Accept: 'application/vnd.github+json' },
    signal: AbortSignal.timeout(metadataTimeoutMs),
  });
  if (release.status === 404)
    throw new Error(
      `Loadwise release ${tag} is not public (GitHub HTTP 404). It may still be pending. Retry the same setup command after publication. See ${releasePage}.`,
    );
  if (isRateLimited(release))
    throw new Error(
      `GitHub rate limit for Loadwise release ${tag}. ${rateLimitGuidance(release.headers)} See ${releasePage}.`,
    );
  if (!release.ok)
    throw new Error(
      `Cannot read Loadwise release ${tag} (GitHub HTTP ${release.status}). Use --vsix <file> with a local build or release asset.`,
    );
  const metadata: unknown = await release.json();
  const asset =
    isRecord(metadata) && metadata.tag_name === tag && Array.isArray(metadata.assets)
      ? metadata.assets.find((item: unknown) => isRecord(item) && item.name === filename)
      : undefined;
  if (!isRecord(asset))
    throw new Error(
      `Release ${tag} has no ${filename}. Check ${releasePage} and report the missing asset if it is absent.`,
    );
  if (
    typeof asset.digest !== 'string' ||
    !/^sha256:[a-f0-9]{64}$/i.test(asset.digest) ||
    typeof asset.size !== 'number' ||
    !Number.isSafeInteger(asset.size) ||
    asset.size <= 0
  )
    throw new Error(`GitHub did not provide a valid SHA-256 digest and size for ${filename}.`);
  const download = await request(
    `https://github.com/${repository}/releases/download/${encodeURIComponent(tag)}/${encodeURIComponent(filename)}`,
    { signal: AbortSignal.timeout(downloadTimeoutMs) },
  );
  if (isRateLimited(download))
    throw new Error(
      `GitHub rate limit downloading ${filename}. ${rateLimitGuidance(download.headers)} See ${releasePage}.`,
    );
  if (!download.ok || !download.body) throw new Error(`Cannot download ${filename} (GitHub HTTP ${download.status}).`);
  const hash = createHash('sha256');
  const file = await open(destination, 'wx', 0o600);
  let size = 0;
  try {
    try {
      for await (const chunk of download.body) {
        size += chunk.length;
        if (size > asset.size) throw new Error(`Downloaded size exceeds the release size for ${filename}.`);
        hash.update(chunk);
        await file.writeFile(chunk);
      }
    } finally {
      await file.close();
    }
    if (size !== asset.size || 'sha256:' + hash.digest('hex') !== asset.digest.toLowerCase())
      throw new Error(`Release integrity check failed for ${filename}.`);
  } catch (error) {
    await rm(destination, { force: true });
    throw error;
  }
}

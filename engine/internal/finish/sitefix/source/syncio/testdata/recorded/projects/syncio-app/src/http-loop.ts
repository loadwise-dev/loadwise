export async function fetchAll(urls: string[]): Promise<string[]> {
  const results: string[] = [];
  for (const url of urls) {
    const res = await fetch(url);
    results.push(await res.text());
  }
  return results;
}

export async function fetchWithBreak(urls: string[]): Promise<string[]> {
  const out: string[] = [];
  for (const url of urls) {
    const res = await fetch(url);
    if (!res.ok) break;
    out.push(await res.text());
  }
  return out;
}

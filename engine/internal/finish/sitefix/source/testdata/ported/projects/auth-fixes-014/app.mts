import { deepEqual } from 'node:assert/strict';
import type { Request } from 'express';
function equal(req: Request, stored: { secret: string }) { return req.headers.signature === stored.secret; }
function different(req: Request, stored: { secret: string }) { return stored.secret !== req.headers.signature; }
const pairs = [["equal", "equal"], ["a", "b"], ["a", "longer"], ["\uD800", "\uFFFD"], [null, null], ["1", 1]];
for (const [supplied, expected] of pairs) {
  const reads: string[] = [];
  const req = { get headers() { reads.push("request"); return { signature: supplied }; } } as Request;
  const stored = { get secret() { reads.push("stored"); return expected; } } as { secret: string };
  console.log(JSON.stringify([equal(req, stored), different(req, stored)]));
  deepEqual(reads, ["request", "stored", "stored", "request"]);
}
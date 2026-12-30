import type { RedisClientType } from 'redis';

declare const redis: RedisClientType;

export function subscriptionKeys(pattern: string) {
  return redis.keys(pattern); // expect: redis-keys-command
}

export function rawSubscriptionKeys(pattern: string) {
  return redis.sendCommand(['KEYS', pattern]); // expect: redis-keys-command
}

export function subscriptionKeysByPage(pattern: string) {
  return redis.scanIterator({ MATCH: pattern }); // clean: redis-keys-command
}

export function subscriptionValue(key: string) {
  return redis.sendCommand(['GET', key]); // clean: redis-keys-command
}

export function localSubscriptionKeys(subscriptions: Map<string, string>) {
  return subscriptions.keys(); // clean: redis-keys-command
}

declare function fetchPlan(userId: string): Promise<string>;
const planCache = new Map<string, string>();
const recentPlanCache = new Map<string, string>();
const maxEntries = 256;

export async function planFor(userId: string) {
  const cached = planCache.get(userId);
  if (cached) return cached;
  const plan = await fetchPlan(userId);
  planCache.set(userId, plan); // expect: unbounded-module-cache
  return plan;
}

export async function recentPlanFor(userId: string) {
  const cached = recentPlanCache.get(userId);
  if (cached) return cached;
  const plan = await fetchPlan(userId);
  if (recentPlanCache.size >= maxEntries) recentPlanCache.clear();
  recentPlanCache.set(userId, plan); // clean: unbounded-module-cache
  return plan;
}

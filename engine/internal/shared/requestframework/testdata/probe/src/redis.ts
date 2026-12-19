import Redis from 'ioredis';

const redis = new Redis();
let counter = 0;
declare function nextKey(): string;

export async function plainIncrement(key: string, amount: number) {
  const current = Number(await redis.get(key));
  await redis.set(key, String(current + amount));
}

export async function hashIncrement(key: string, field: string) {
  const current = parseInt((await redis.hget(key, field)) ?? '0', 10);
  await redis.hset(key, field, `${current - 1}`);
}

export async function inlineRead(key: string) {
  await redis.set(key, String(Number(await redis.get(key)) + 1));
}

export async function unaryPlus(key: string) {
  const raw = await redis.get(key);
  const current = +raw!;
  await redis.set(key, String(current + 1));
}

export async function multiWithoutWatch(key: string) {
  const current = Number(await redis.get(key));
  await redis
    .multi()
    .set(key, String(current + 1))
    .exec();
}

export async function multiWithWatch(key: string) {
  await redis.watch(key);
  const current = Number(await redis.get(key));
  await redis
    .multi()
    .set(key, String(current + 1))
    .exec();
}

export async function multiWatchThenUnwatch(key: string) {
  await redis.watch(key);
  const current = Number(await redis.get(key));
  await redis.unwatch();
  await redis
    .multi()
    .set(key, String(current + 1))
    .exec();
}

export async function pipelineStored(key: string) {
  const current = Number(await redis.get(key));
  const batch = redis.pipeline();
  batch.set(key, String(current + 1));
  await batch.exec();
}

export async function multiStored(key: string) {
  await redis.watch(key);
  const current = Number(await redis.get(key));
  const batch = redis.multi();
  if (current > 5) {
    return;
  }
  batch.set(key, String(current + 1));
  await batch.exec();
}

export async function reassignedKey(key: string) {
  let target = key;
  const current = Number(await redis.get(target));
  target = 'snapshot';
  await redis.set(target, String(current + 1));
}

export async function callInKey() {
  const current = Number(await redis.get(nextKey()));
  await redis.set(nextKey(), String(current + 1));
}

export async function replacedValue(key: string, flag: boolean) {
  let current = Number(await redis.get(key));
  if (flag) {
    current = 5;
  } else {
    current = 6;
  }
  await redis.set(key, String(current + 1));
}

export async function replacedByHelper(key: string) {
  let current = Number(await redis.get(key));
  const reset = () => {
    current = 0;
  };
  reset();
  await redis.set(key, String(current + 1));
}

export async function differentClient(key: string, other: Redis) {
  const current = Number(await other.get(key));
  await redis.set(key, String(current + 1));
}

export async function watchHelper(key: string) {
  const clear = async () => {
    await redis.unwatch();
  };
  await redis.watch(key);
  const current = Number(await redis.get(key));
  await clear();
  await redis
    .multi()
    .set(key, String(current + 1))
    .exec();
}

export async function nonArithmetic(key: string) {
  const current = await redis.get(key);
  await redis.set(key, current + 'x');
}

export async function keyFromObject(config: { prefix: string }) {
  const current = Number(await redis.get(config.prefix));
  await redis.set(config.prefix, String(current + 1));
}

export async function frozenKey() {
  const settings = Object.freeze({ prefix: 'points' });
  await redis.watch(settings.prefix);
  const current = Number(await redis.get(settings.prefix));
  await redis
    .multi()
    .set(settings.prefix, String(current + 1))
    .exec();
}

export async function branchWatch(key: string, flag: boolean) {
  await redis.watch(key);
  const current = Number(await redis.get(key));
  if (flag) {
    await redis.unwatch();
  }
  await redis
    .multi()
    .set(key, String(current + 1))
    .exec();
}

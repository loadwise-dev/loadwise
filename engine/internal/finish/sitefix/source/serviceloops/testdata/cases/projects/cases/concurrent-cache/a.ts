async function dropCache(id: string) {
  await redis.del(id);
}

export async function run(ids: string[]) {
  for (const id of ids) {
    await dropCache(id);
  }
}

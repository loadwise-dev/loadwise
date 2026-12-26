async function dropCache(id: string) {
  await redis.del(id);
}

export async function run(ids: string[]) {
  await db.transaction(async () => {
    for (const id of ids) {
      await dropCache(id);
    }
  });
}

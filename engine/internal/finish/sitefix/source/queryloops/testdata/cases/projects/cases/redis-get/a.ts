export async function run(items: Item[]) {
  for (const item of items) {
    const key = `user:${item.id}`;
    const hit = await client.get(key);
    use(hit);
  }
}

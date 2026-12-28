export async function run() {
  const live = /** @type {object[]} */ (await users.findBy({ live: true })).length;
  return live;
}

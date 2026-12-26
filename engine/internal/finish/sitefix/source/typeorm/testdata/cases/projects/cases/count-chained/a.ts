export async function run() {
  return 1 + (await users.findBy({ live: true })).length;
}

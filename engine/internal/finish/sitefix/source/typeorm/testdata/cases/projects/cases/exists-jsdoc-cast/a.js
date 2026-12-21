export async function run(id) {
  if (/** @type {any} */ (await users.findOne({ where: { id } }))) return 1;
}

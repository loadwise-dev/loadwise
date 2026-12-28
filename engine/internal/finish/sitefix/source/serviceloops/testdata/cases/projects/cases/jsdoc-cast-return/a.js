async function findUser(id) {
  return /** @type {any} */ (prisma.user.findUnique({ where: { id } }));
}

export async function run(ids) {
  for (const id of /** @type {string[]} */ (ids)) {
    const user = /** @type {any} */ (await findUser(id));
    use(user);
  }
}

async function findUser(id) {
  return prisma.user.findUnique({ where: { id } });
}

/** @param {string[]} ids */
export async function run(ids) {
  for (const id of ids) {
    const user = await findUser(id);
    use(user);
  }
}

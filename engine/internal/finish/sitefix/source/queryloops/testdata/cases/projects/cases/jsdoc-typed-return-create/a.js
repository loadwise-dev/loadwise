export async function run(names) {
  await Promise.all(names.map((name) => {
    /** @type {any} */
    return prisma.user.create({ data: { name } });
  }));
}

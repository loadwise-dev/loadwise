export async function run(items) {
  for (const item of items) {
    await prisma.user.create({ data: { name: /** @type {string} */ (item.name) } });
  }
}

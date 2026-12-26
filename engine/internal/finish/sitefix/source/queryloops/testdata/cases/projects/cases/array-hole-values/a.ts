export async function run(entries: Map<string, string>) {
  for (const [, id] of entries.entries()) {
    const user = await prisma.user.findUnique({ where: { id } });
    use(user);
  }
}

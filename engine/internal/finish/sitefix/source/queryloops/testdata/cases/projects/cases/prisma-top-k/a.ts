export async function run() {
  return (await prisma.post.findMany({ where: { live: true }, orderBy: [{ id: 'asc' }] })).sort((a, b) => b.score - a.score).slice(0, 1_0);
}

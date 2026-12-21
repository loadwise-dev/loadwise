export async function run() {
  const post = (await prisma.post.findMany({ where: { live: true } }))[0];
  if (!post) return;
  return post.title;
}

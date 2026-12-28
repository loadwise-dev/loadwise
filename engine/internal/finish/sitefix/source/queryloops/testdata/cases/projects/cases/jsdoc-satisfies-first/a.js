export async function run() {
  /** @satisfies {object} */
  const post = (await prisma.post.findMany())[0];
  if (!post) return;
  return post.title;
}

async function findPosts(id: number, live: boolean) {
  const posts = await prisma.post.findMany({ where: { authorId: id, live }, orderBy: { id: 'asc' } });
  return posts.map((post) => post.title);
}

export async function run(ids: number[]) {
  return Promise.all(ids.map((id) => findPosts(id, true)));
}

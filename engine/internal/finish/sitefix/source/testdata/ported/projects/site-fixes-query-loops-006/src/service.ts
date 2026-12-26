import { Repository } from 'typeorm';
type Post = { id: number, authorId: number, title: string };
declare const postRepository: Repository<Post>;
export async function titles(authors: { id: number }[], items: { authorId: number }[]) {
  for (const author of authors) {
    const posts = await postRepository.find({ where: { authorId: author.id }, order: { id: 'DESC' } });
    console.log(posts.map((post) => post.title));
  }
  for (const item of items) {
    console.log(await postRepository.findBy({ authorId: item.authorId }));
  }
}
// Blog load: posts and tags are independent, but the author request needs the first post.
export async function load({ fetch }) {
  const postsResponse = await fetch('/api/posts');
  const tagsResponse = await fetch('/api/tags'); // expect: svelte-load-fetch-waterfall
  const posts = await postsResponse.json();
  const author = await fetch(`/api/authors/${posts[0].authorId}`); // clean: svelte-load-fetch-waterfall
  return { posts, tags: await tagsResponse.json(), author: await author.json() };
}

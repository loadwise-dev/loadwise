<!-- Blog post whose second request needs the first one's author id. -->
<script setup lang="ts">
useSeoMeta({ title: 'Post', description: 'A travel note.' });

const route = useRoute();
const { data: post } = await useFetch(`/api/posts/${route.params.slug}`);
const authorId = computed(() => post.value?.authorId);
const { data: author } = await useFetch(() => `/api/authors/${authorId.value}`); // clean: nuxt-fetch-waterfall
</script>

<template>
  <article>{{ post }} by {{ author }}</article>
</template>

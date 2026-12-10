<!-- Blog index that awaits two independent requests one after the other. -->
<script setup lang="ts">
useSeoMeta({ title: 'Blog', description: 'Travel notes.' });

const { data: posts } = await useFetch('/api/posts');
const { data: tags } = await useFetch('/api/tags'); // expect: nuxt-fetch-waterfall
</script>

<template>
  <ul>
    <li v-for="post in posts" :key="post.id">{{ post.title }}</li>
  </ul>
  <p>{{ tags }}</p>
</template>

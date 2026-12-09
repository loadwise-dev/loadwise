<!--
  Vue todo lists. The positive keys editable rows by the index; the negatives key by id or render rows
  with plain text only.
-->
<template>
  <ul>
    <!-- expect-next: vue-index-as-key -->
    <li v-for="(todo, index) in todos" :key="index"><input v-model="todo.title" /></li>
    <!-- clean-next: vue-index-as-key -->
    <li v-for="(todo, index) in todos" :key="todo.id"><input v-model="todo.title" /></li>
    <!-- clean-next: vue-index-as-key -->
    <li v-for="(todo, index) in todos" :key="index">{{ todo.title }}</li>
  </ul>
</template>

<script setup lang="ts">
defineProps<{ todos: { id: string; title: string }[] }>();
</script>

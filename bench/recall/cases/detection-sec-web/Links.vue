<!--
  Account links. Positives bind a route query value or an untraced value at the start of a link,
  form action or frame source; negatives start the URL with a path or a fixed scheme, or bind it
  outside a URL attribute.
-->
<script setup>
import { useRoute } from 'vue-router';

defineProps({ profile: Object, embedUrl: String });
const route = useRoute();
</script>

<template>
  <nav>
    <!-- expect-next: template-javascript-url -->
    <a :href="$route.query.next">Continue</a>
    <!-- expect-next: template-javascript-url -->
    <a :href="route.query.redirect">Back to where you were</a>
    <!-- expect-next: template-javascript-url -->
    <a :href="profile.website">Website</a>
    <!-- expect-next: template-javascript-url -->
    <iframe :src="embedUrl" title="Preview"></iframe>
    <!-- clean-next: template-javascript-url -->
    <a :href="`/users/${profile.id}`">Profile</a>
    <!-- clean-next: template-javascript-url -->
    <a :href="'mailto:' + profile.email">Email</a>
    <!-- clean-next: template-javascript-url -->
    <img :src="profile.avatar" alt="" />
    <!-- clean-next: template-javascript-url -->
    <RouterLink :to="route.query.next">Next</RouterLink>
  </nav>
</template>

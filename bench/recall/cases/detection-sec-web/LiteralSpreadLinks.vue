<template>
  <!-- expect-next: template-javascript-url -->
  <a v-bind="{ href: profile.website }">Profile</a>

  <!-- clean-next: template-javascript-url -->
  <a v-bind="{ href: profile.website }" href="/help">Help</a>
</template>

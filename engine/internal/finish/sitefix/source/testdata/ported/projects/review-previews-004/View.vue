<template>
  <!-- loadwise-reviewed vue-v-for-missing-key -- previous line -->
  <div v-for="item of items" />
  <div v-for="item of items" /> <!-- loadwise-reviewed vue-v-for-missing-key -- same line -->
  <div v-for="item of items" />
</template>
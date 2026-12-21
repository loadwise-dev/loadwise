<template>
  <ul>
    <li v-for="item in items" :id="item.id">{{ item.name }}</li>
    <li v-for="other in others">{{ other.label }}</li>
  </ul>
</template>

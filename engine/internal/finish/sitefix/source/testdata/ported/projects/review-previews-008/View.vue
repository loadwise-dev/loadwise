<template>
  <div v-for="row in rows" v-bind="{ key: row.id }" />
  <div v-for="row in rows" v-bind="row.attributes" />
  <div v-for="row in rows" :[attribute]="row.id" />
  <div v-for="row in rows" :id="row.id" />
  <div v-for="row in rows" v-on="listeners" />
</template>
<template>
<div v-for="(row, index) in rows" :key="row.uid" :id="row.uid" v-show="show">{{ row.text }}</div>
<div v-for="row in rows" :id="row.uid + row.kind">{{ row.text }}</div>
<div v-for="row in rows" :key="row.uid" :id="row.uid">{{ row.text }}</div>
</template>
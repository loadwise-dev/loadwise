package corerules_test

import "testing"

func TestAltThatVueHandsToTheRootImage(t *testing.T) {
	const page, rule = "/p/src/BaseImage.vue", "a11y-img-missing-alt"
	const image = `<template><img loading="lazy" :src="address" /></template><script setup>const props = defineProps(['src'])</script>`
	const named = `<BaseImage src="/a.svg" alt="" class="logo" />`
	const bound = `<base-image :src="icon" :alt="app.name"></base-image>`
	const bare = `<BaseImage src="/b.svg" />`
	project := func(component, uses string) map[string]string {
		return map[string]string{
			"/p/package.json": `{"name":"desk","private":true}`,
			page:              component,
			"/p/src/App.vue":  `<script setup>import BaseImage from "./BaseImage.vue";</script><template><div>` + uses + `</div></template>`,
		}
	}
	bundled := project(image, named)
	bundled["/p/dist/app.js"] = "const BaseImage = render(); mount(BaseImage)"
	namesake := project(image, named)
	namesake["/p/src/shop/BaseImage.vue"] = `<template><img :src="src" alt="" /></template>`
	checkProjects(t, []projectExample{
		{"another component of the same name", page, rule, namesake, false},
		{"alt that is never there", page, rule, project(image, `<BaseImage src="/a.svg" :alt="undefined" />`), false},
		{"committed bundle", page, rule, bundled, true},
		{"every use has alt", page, rule, project(image, named+bound), true},
		{"one use of four lacks it", page, rule, project(image, named+bound+named+bare), true},
		{"half of the uses lack it", page, rule, project(image, named+bare), false},
		{"no use", page, rule, project(image, ""), false},
		{"dynamic component", page, rule, project(image, named+`<component :is="BaseImage" />`), false},
		{"declared prop", page, rule, project(`<template><img :src="src" /></template><script setup>defineProps(['src', 'alt'])</script>`, named), false},
		{"attributes kept back", page, rule, project(image+`<script>export default { inheritAttrs: false }</script>`, named), false},
		{"image inside the root", page, rule, project(`<template><figure><img :src="src" /></figure></template>`, named), false},
		{"published package", page, rule, map[string]string{
			"/p/package.json": `{"name":"desk","main":"index.js"}`, page: image,
			"/p/src/App.vue": `<template>` + named + `</template>`,
		}, false},
	})
}

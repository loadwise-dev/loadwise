package corerules_test

import "testing"

func TestSvgRoleFallback(t *testing.T) {
	const html, jsx, vue = "/app/page.html", "/app/Page.tsx", "/app/Page.vue"
	const svgName = "a11y-svg-image-missing-name"
	for _, example := range []struct {
		page, source string
		want         int
	}{
		{html, `<svg role="image img"></svg>`, 1},
		{jsx, `const Icon = () => <svg role="future IMG none" />`, 1},
		{jsx, `const Icon = () => <svg role="future&#32;img" />`, 1},
		{jsx, `const Icon = () => <svg role={"future&#32;img"} />`, 0},
		{html, `<svg role="image img"><title>Zoom</title></svg>`, 0},
		{html, `<svg role="presentation img"></svg>`, 0},
		{vue, `<template><svg role="unknown image" /></template>`, 1},
		{jsx, `const Icon = () => <svg role={role} />`, 0},
		{jsx, `const Icon = () => <svg {...props} role="future img" />`, 0},
		{jsx, `const Icon = () => <CustomIcon role="future img" />`, 0},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, svgName); got != example.want {
			t.Errorf("%q: got %d %s findings, want %d", example.source, got, svgName, example.want)
		}
	}
}

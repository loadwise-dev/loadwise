package filesindex

import "testing"

func TestComponentSanitizerImports(t *testing.T) {
	for _, test := range []struct {
		source  string
		visible bool
	}{
		{"import * as clean from 'dompurify'", true},
		{"import * as clean from 'isomorphic-dompurify'", true},
		{"import clean from 'dompurify'", true},
		{"import type * as clean from 'dompurify'", false},
		{"import * as clean from 'other'", false},
		{"import {clean} from 'dompurify'", false},
	} {
		markup := "<script setup>" + test.source + "</script>" + `<template><div v-html="clean.sanitize(notice)"></div></template>`
		result := CheckComponentMarkup("Preview.vue", markup)
		if result.SkipReason != "" || (len(result.Findings) == 0) != test.visible {
			t.Errorf("%s: %d findings, skip %q", test.source, len(result.Findings), result.SkipReason)
		}
	}
}

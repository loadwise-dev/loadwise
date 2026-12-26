package corerules_test

import (
	"strings"
	"testing"
)

const tabindexRule = "a11y-positive-tabindex"

func inRepository(files map[string]string) map[string]string {
	files["/p/.git/HEAD"] = "main"
	return files
}

func TestPageSignedByEarlierEditorAuthor(t *testing.T) {
	const page = "/p/modules/mail/fckeditor/editor/dialog/fck_replace.html"
	const notice = "<!DOCTYPE html>\n<!--\n * FCKeditor - The text editor for Internet - http://www.fckeditor.net\n * Copyright (C) 2003-2010 Frederico Caldeira Knabben\n-->\n"
	const body = `<html><head><title>Replace</title></head><body><input id="find" tabindex="1" aria-label="Find"></body></html>`
	checkProjects(t, []projectExample{
		pageAt("editor dialog", page, tabindexRule, notice+body, true),
		pageAt("editor dialog, presentation rule", page, langRule, notice+body, true),
		pageAt("project page that names the editor", page, tabindexRule, "<!-- Copyright (C) 2020 Shop Ltd. Uses FCKeditor by Frederico Caldeira Knabben. -->\n"+body, false),
	})
}

func TestSampleInsidePublisherLibraryFolder(t *testing.T) {
	const page = "/p/assets/plugins/ckeditor/skins/flat/sample/sample.html"
	const licence = "Software License Agreement\n==========================\n\nCKEditor - The text editor for Internet\nCopyright (c) 2003-2015, CKSource - Frederico Knabben. All rights reserved.\n"
	const sample = `<html><head><title>Skin sample</title></head><body><a href="/download">here</a></body></html>`
	const linkRule = "a11y-link-text-not-descriptive"
	files := func(licencePath, manifest string) map[string]string {
		return inRepository(map[string]string{page: sample, licencePath: licence, "/p/package.json": manifest})
	}
	checkProjects(t, []projectExample{
		{"sample of a skin in the editor's folder", page, linkRule, files("/p/assets/plugins/ckeditor/LICENSE.md", `{"name":"shop"}`), true},
		{"publisher licence at the project root", page, linkRule, files("/p/LICENSE.md", `{"name":"shop"}`), false},
		{"own page beside another licence", page, linkRule, inRepository(map[string]string{
			page: sample, "/p/assets/plugins/ckeditor/LICENSE.md": "MIT License\n\nCopyright (c) 2020 Shop Ltd.\n", "/p/package.json": `{"name":"shop"}`,
		}), false},
		{"the project's own build of the editor", page, linkRule, inRepository(map[string]string{
			page: sample, "/p/assets/plugins/ckeditor/LICENSE.md": licence, "/p/assets/plugins/ckeditor/package.json": `{"name":"shop-ckeditor"}`,
			"/p/package.json": `{"name":"shop"}`,
		}), false},
		{"the publisher's own repository", page, linkRule, files("/p/assets/plugins/ckeditor/LICENSE.md", `{"name":"ckeditor4-dev"}`), false},
	})
}

func TestPageOfForeignComposerPackage(t *testing.T) {
	const page = "/p/libraries/purifier/smoketests/basic/elements.html"
	const markup = `<html lang="en"><head><title>Smoketest</title></head><body><div onclick="go()">Go</div></body></html>`
	const clickRule = "a11y-clickable-non-interactive"
	const library = `{"name":"someone/purifier","type":"library","authors":[{"name":"Some One"}]}`
	const project = `{"name":"school/sis","type":"application","authors":[{"name":"School Team"}]}`
	files := func(libraryManifest, projectManifest, licence string) map[string]string {
		return inRepository(map[string]string{
			page: markup, "/p/libraries/purifier/composer.json": libraryManifest, "/p/libraries/purifier/" + licence: "LGPL",
			"/p/composer.json": projectManifest,
		})
	}
	checkProjects(t, []projectExample{
		{"library of other authors", page, clickRule, files(library, project, "LICENSE"), true},
		{"no licence of its own", page, clickRule, files(library, project, "NOTES"), false},
		{"same vendor", page, clickRule, files(strings.Replace(library, "someone/", "school/", 1), project, "LICENSE"), false},
		{"same author", page, clickRule, files(strings.Replace(library, "Some One", "School Team", 1), project, "LICENSE"), false},
		{"project names no authors", page, clickRule, files(library, `{"name":"laravel/laravel","type":"project"}`, "LICENSE"), false},
		{"installed as a local package", page, clickRule, files(library, strings.Replace(project, `"type"`, `"repositories":[{"type":"path","url":"./libraries/*"}],"type"`, 1), "LICENSE"), false},
		{"replaced by the project", page, clickRule, files(library, strings.Replace(project, `"type"`, `"replace":{"someone/purifier":"self.version"},"type"`, 1), "LICENSE"), false},
		{"no project manifest", page, clickRule, inRepository(map[string]string{
			page: markup, "/p/libraries/purifier/composer.json": library, "/p/libraries/purifier/LICENSE": "LGPL",
		}), false},
	})
}

func TestPdfViewerCopiedIntoServerTemplate(t *testing.T) {
	const page = "/p/lms/templates/pdf_viewer.html"
	const viewer = `{% load static %}<!doctype html><html lang="en"><head><title>PDF</title></head><body><div id="outerContainer"><div id="mainContainer">` +
		`<div id="toolbarContainer"></div><div id="secondaryToolbar"></div><div id="findbar"></div><div class="sidebar" role="landmark">Comments</div><div id="viewerContainer"></div></div></div><div id="printContainer"></div></body></html>`
	checkProjects(t, []projectExample{
		pageAt("recent viewer release", page, roleRule, viewer, true),
		pageAt("own book page with some of the ids", page, roleRule, strings.Replace(viewer, `<div id="printContainer"></div>`, "", 1), false),
		pageAt("language of the serving project", page, langRule, strings.Replace(viewer, ` lang="en"`, "", 1), false),
	})
}

package corerules_test

import "testing"

func TestImageNamedByPageScript(t *testing.T) {
	const page = "/p/speed.html"
	const imageRule = "a11y-img-missing-alt"
	example := func(name, image, script string, contextual bool) projectExample {
		return repositoryPage(name, page, imageRule, htmlBody(image+`<script>`+script+`</script>`), contextual)
	}
	const empty = `<img src="" id="result">`
	const both = `byId("x"); $("result").src = url; $("result").alt = text`
	checkProjects(t, []projectExample{
		example("source and alt written together", empty, both, true),
		example("no src attribute, jQuery calls", `<img id="result">`, `$("#result").attr("src", url).x; $('#result').attr('alt', text)`, true),
		example("only the source is written", empty, `$("result").src = url`, false),
		example("a second path gives a source alone", empty, both+`; $("result").src = other`, false),
		example("alt of another element", empty, `$("result").src = url; $("results").alt = text`, false),
		example("source written in the markup", `<img src="a.png" id="result">`, both, false),
		example("bound source", `<img :src="url" id="result">`, both, false),
		example("source set in the markup", `<img srcset="a.png 2x" id="result">`, both, false),
		example("source bound in brackets", `<img [src]="url" id="result">`, both, false),
		example("alt written before the source", empty, `$("result").alt = text; $("result").src = url`, true),
		example("alt cleared", empty, `$("result").src = url; $("result").alt = ""`, false),
		example("alt written on one path only", empty, `$("result").src = url; if (text) $("result").alt = text`, false),
		example("alt written first on one path only", empty, `if (text) $("result").alt = text; $("result").src = url`, false),
		example("alt written after an early return", empty, `$("result").src = url; if (!text) return; $("result").alt = text`, false),
		example("written in separate functions", empty, `function show() { $("result").src = url; } function name() { $("result").alt = text; }`, false),
		example("a variable holds the image too", empty, both+`; const image = $("result"); image.src = other`, false),
		example("alt commented out", empty, "$(\"result\").src = url;\n// $(\"result\").alt = text", false),
		example("source written through an object", `<img id="result">`, both+`; $("#result").attr({ src: other })`, false),
		example("source written through the id's global", empty, both+`; result.src = other`, false),
	})
}

func TestPageAssembledByMakefile(t *testing.T) {
	const page = "/p/ui/offline.html"
	example := func(name, makefile string, contextual bool) projectExample {
		return repositoryPage(name, page, viewportRule,
			`<html lang="en"><head><title>A</title><meta name="viewport" content="width=device-width, user-scalable=no"></head><body></body></html>`,
			contextual, "/p/Makefile", makefile)
	}
	checkProjects(t, []projectExample{
		example("started over and appended to", "offline:\n\techo > ui/offline.html\n\tcat ui/index.html >> ui/offline.html\n", true),
		example("only appended to", "stamp:\n\tdate >> ui/offline.html\n", false),
		example("another page", "offline:\n\techo > ui/other.html\n\tcat a >> ui/other.html\n", false),
		example("commented out", "offline:\n\t# echo > ui/offline.html\n\t# cat a >> ui/offline.html\n", false),
		example("written in another folder", "offline:\n\tcd dist && echo > ui/offline.html && cat a >> ui/offline.html\n", false),
		example("moved to another folder on the line before", "offline:\n\tcd dist; \\\n\techo > ui/offline.html; \\\n\tcat a >> ui/offline.html\n", false),
		example("scaffolded by hand-written lines", "init:\n\techo '<html>' > ui/offline.html\n\techo '</html>' >> ui/offline.html\n", false),
		example("reads itself first", "banner:\n\tcp ui/offline.html tmp\n\tcat banner > ui/offline.html\n\tcat tmp >> ui/offline.html\n", false),
		example("started and appended to by different recipes", "clean:\n\techo > ui/offline.html\nstamp:\n\tcat a >> ui/offline.html\n", false),
		example("only copied", "offline:\n\tcp ui/offline.html dist/\n", false),
	})
}

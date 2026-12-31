package authorship

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// product is a widely used program or library that projects copy into their tree. Its banner, body or anchor is what
// proves a copy: a file or folder name alone never does.
type product struct {
	name string
	// The names a project has when it is the product, its organisation or one of its plugins.
	keys []string
	// A plain substring of the banner, so that most files never reach the pattern.
	hint string
	// A comment at the top of each file of the product.
	banner *regexp.Regexp
	// Narrows banner and body to paths where the product puts such a file.
	path *regexp.Regexp
	// The code of a file without a banner, read only when path matches.
	body *regexp.Regexp
	// Files that show a folder to be a copy, relative to that folder. All of them must be there, and the first must carry
	// the banner or the body.
	anchors []string
	// The file that carries the banner or the body where the first anchor does not. A minified one is often missing from
	// the list of the project's files.
	proof string
	// The files of such a folder that are the product's own, relative to it.
	covers *regexp.Regexp
	// The product comments its own code in Chinese, so such comments in a copy say nothing about who edited it.
	commentsInChinese bool
}

func pattern(expression string) *regexp.Regexp { return regexp.MustCompile(expression) }

// commentLine starts an expression at the beginning of a line of a comment, so that prose that mentions a product in
// passing does not match.
const commentLine = `(?m)^[\s/*!#;]*`

// opening starts an expression at the start of a comment. Headers list the libraries that a file needs on later lines,
// with their names, releases and addresses.
const opening = `^[\s/*!#=-]*`

var (
	ueditor = pattern(`(?i)` + commentLine + `(?:ueditor(?:\s*mini版本)?)[ \t\r]*\n[\s*]*version:`)
	drawio  = pattern(`Copyright \(c\) \d{4}(?:-\d{4})?, (?:JGraph|draw\.io AG)`)
	// The sources of a release carry no number, so their link to the repository has to follow.
	// A team starts a module of its own from one of them and keeps the link, so the title has to be one that ships.
	semanticBanner = pattern(`(?i)` + commentLine + `(?:Semantic|Fomantic)[ -]UI(?: \d+\.\d+(?:\.\d+)? - |(?: x\.x)? - (?:` + strings.Join(strings.Fields(semanticTitles), "|") + `)(?: Validation| Bar)?[ \t\r]*\n[\s*#]*https?://github\.com/(?:semantic-org/semantic-ui|fomantic/fomantic-ui))`)
	htmlPurifier   = pattern(`HTML Purifier is an HTML filter`)
	documentSkill  = pattern(`(?m)^license: Proprietary\. LICENSE\.txt has complete terms`)
	// Teams add dialogs, source plugins and server scripts to an editor, so only the dialogs that it ships count.
	ueditorFiles = pattern(`^(?:dialogs/(?:(?:anchor|attachment|background|charts|emotion|formula|gmap|help|image|insertframe|link|map|music|preview|scrawl|searchreplace|snapscreen|spechars|table|template|video|webapp|wordimage)/[\w-]+\.(?:js|css|html)|internal\.js)|lang/(?:en|zh-cn)/[\w-]+\.js|(?:themes|third-party)/.*\.(?:js|css))$`)
	// Teams keep their own mail scripts beside the examples.
	phpmailerFiles = pattern(`^(?:language|test|examples/scripts)/|^examples/(?:index|contents|contentsutf8)\.html$`)
	// A team that writes its own mode or addon starts from one of CodeMirror's and often keeps the header, so the file
	// has to be named as one that CodeMirror ships.
	codeMirrorFile = pattern(`(?:^|/)(?:` + strings.Join(strings.Fields(codeMirrorNames), "|") + `)(?:\.min)?\.(?:js|css)$`)
)

const semanticTitles = `accordion ad api breadcrumb button calendar card checkbox colorize comment container dimmer divider
	dropdown embed emoji feed flag flyout form grid header icon image input item label list loader menu message modal nag
	placeholder popup progress rail rating reset reveal search segment shape sidebar site slider state statistic step sticky
	tab table text toast transition video visibility visit`

const codeMirrorNames = `codemirror apl asciiarmor asterisk brainfuck clike clojure cmake cobol coffeescript
	commonlisp crystal css cypher d dart diff django dockerfile dtd dylan ebnf ecl eiffel elm erlang factor fcl forth
	fortran gas gfm gherkin go groovy haml handlebars haskell haskell-literate haxe htmlembedded htmlmixed http idl jade
	javascript jinja2 jsx julia livescript lua markdown mathematica mbox meta mirc mllike modelica mscgen mumps nginx nsis
	ntriples octave oz pascal pegjs perl php pig powershell properties protobuf pug puppet python q r rpm rst ruby rust sas
	sass scheme shell sieve slim smalltalk smarty solr soy sparql spreadsheet sql stex stylus swift tcl textile tiddlywiki
	tiki toml tornado troff ttcn ttcn-cfg turtle twig vb vbscript velocity verilog vhdl vue wast webidl xml xquery yacas
	yaml yaml-frontmatter z80 emacs sublime vim comment continuecomment dialog fullscreen panel placeholder rulers
	autorefresh closebrackets closetag continuelist matchbrackets matchtags trailingspace brace-fold comment-fold foldcode
	foldgutter indent-fold markdown-fold xml-fold anyword-hint css-hint html-hint javascript-hint show-hint sql-hint
	xml-hint coffeescript-lint css-lint html-lint javascript-lint json-lint lint yaml-lint merge loadmode multiplex overlay
	simple colorize runmode runmode-standalone runmode\.node annotatescrollbar scrollpastend simplescrollbars jump-to-line
	match-highlighter matchesonscrollbar search searchcursor active-line mark-selection selection-pointer tern worker
	hardwrap`

var products = []*product{
	{name: "QR Code Generator", keys: []string{"qrcodegenerator", "kazuhikoarase"}, hint: "Kazuhiko Arase",
		banner: pattern(commentLine + `QR Code Generator for JavaScript[\s\S]{0,80}Copyright \(c\) \d{4} Kazuhiko Arase`)},
	{name: "openjs.com's shortcut.js", keys: []string{"openjs", "shortcutjs"}, hint: "openjs.com",
		banner: pattern(commentLine + `http://www\.openjs\.com/scripts/events/keyboard_shortcuts[\s\S]{0,80}\bBinny V A\b`)},
	{name: "jQuery.NobleCount", keys: []string{"noblecount"}, hint: "NobleCount",
		banner: pattern(commentLine + `jQuery\.NobleCount[\s\S]{0,80}Jeremy Horn`)},
	// Its header names who changed the first version, which a banner would read as a local change.
	{name: "Flot's spline plugin", keys: []string{"flot"}, path: pattern(`(?:^|/)jquery\.flot\.spline(?:\.min)?\.js$`),
		body: pattern(`Flot plugin that provides spline interpolation for line graphs`)},
	// A page sets the option and calls the lexer of the library too, so the file has to define the lexer.
	{name: "Google Code Prettify", keys: []string{"codeprettify", "googlecodeprettify", "prettify"},
		path: pattern(`(?:^|/)prettify(?:\.min)?\.js$`), body: pattern(`\bPR_SHOULD_USE_CONTINUATION\b[\s\S]*\bcreateSimpleLexer["']?\s*[:=]`)},
	{name: "canvg with Highcharts", keys: []string{"canvg", "highcharts"},
		path: pattern(`(?:^|/)canvas-tools(?:\.src)?\.js$`), body: pattern(`@license canvg\.js[\s\S]*@license Highcharts`)},
	// Teams add plugins of their own to the toolkit, so that folder does not count.
	{name: "JsDoc Toolkit", keys: []string{"jsdoctoolkit", "jsdoc"}, body: pattern(`IO\.include\("lib/JSDOC\.js"\)`),
		anchors: []string{"app/main.js"}, covers: pattern(`^app/(?:(?:frame|handlers|lib|t|test)/|(?:frame|main|run|test)\.js$)`)},
	{name: "the H5P core", keys: []string{"h5p"}, body: pattern(`var H5PUtils = H5PUtils \|\| \{\};`),
		anchors: []string{"js/h5p-utils.js", "js/h5p-data-view.js"}, covers: pattern(`^js/h5p(?:-(?:action-bar|confirmation-dialog|content-type|content-upgrade(?:-process|-worker)?|data-view|display-options|embed|event-dispatcher|hub-registration|hub-sharing|library-details|library-list|resizer|tooltip|utils|version|x-api(?:-event)?))?\.js$`)},
	{name: "Anthropic's document skills", keys: []string{"anthropics", "anthropicskills"}, body: documentSkill,
		anchors: []string{"ooxml/scripts/pack.py", "SKILL.md"}, proof: "SKILL.md", covers: pattern(`^ooxml/scripts/(?:pack|unpack|validate|validation/(?:__init__|base|docx|pptx|redlining))\.py$|^scripts/(?:__init__|document|utilities)\.py$`)},
	{name: "Anthropic's document skills", keys: []string{"anthropics", "anthropicskills"}, body: documentSkill,
		anchors: []string{"recalc.py", "SKILL.md"}, proof: "SKILL.md", covers: pattern(`^recalc\.py$`)},
	{name: "Anthropic's document skills", keys: []string{"anthropics", "anthropicskills"}, body: documentSkill,
		anchors: []string{"scripts/thumbnail.py", "SKILL.md"}, proof: "SKILL.md", covers: pattern(`^scripts/(?:html2pptx\.js|(?:inventory|rearrange|replace|thumbnail)\.py)$`)},
	{name: "draw.io", keys: []string{"drawio", "mxgraph", "jgraph"}, hint: "Copyright (c)", banner: drawio,
		anchors: []string{"js/diagramly/EditorUi.js"}, covers: pattern(`^(?:js/(?:diagramly|grapheditor)|shapes|stencils|mxgraph)/|^(?:clear|dropbox|export3|github|gitlab|onedrive3|open|teams)\.html$`)},
	{name: "mxGraph", keys: []string{"mxgraph", "jgraph", "drawio"}, hint: "JGraph", banner: drawio,
		anchors: []string{"src/view/mxGraph.js"}, covers: pattern(`^(?:src|resources|css|images)/|^mxClient`)},
	{name: "HTML Purifier", keys: []string{"htmlpurifier"}, body: htmlPurifier,
		anchors: []string{"library/HTMLPurifier.php"}, covers: pattern(`^library/HTMLPurifier[./]`)},
	// An application can keep the library among its own folders, so the rest of a release needs its maintenance scripts.
	{name: "HTML Purifier", keys: []string{"htmlpurifier"}, body: htmlPurifier,
		anchors: []string{"library/HTMLPurifier.php", "library/HTMLPurifier.auto.php", "maintenance/generate-includes.php"},
		covers:  pattern(`^(?:benchmarks|configdoc|docs|extras|maintenance|plugins|smoketests|tests)/`)},
	{name: "the Qt Toolkit", keys: []string{"qt", "qt5", "qt6", "qtproject", "qtwebchannel", "qtbase", "qtdeclarative", "qtwebengine", "qtwebkit", "qtquick", "qttools", "qtscript", "qtdoc", "qtcreator"}, hint: "Qt Toolkit",
		banner: pattern(commentLine + `This file is part of the Qt\w+ module of the Qt Toolkit`)},
	{name: "CodeIgniter", keys: []string{"codeigniter"}, hint: "CodeIgniter", path: pattern(`(?:^|/)system/`),
		banner: pattern(commentLine + `(?:@package[ \t]+CodeIgniter\b|This file is part of CodeIgniter 4|CodeIgniter[ \t\r]*\n[\s*]*An open source application development framework)`),
		// The pages that keep a web server from listing its folders carry no banner.
		anchors: []string{"core/CodeIgniter.php"}, covers: pattern(`(?:^|/)index\.html$`)},
	{name: "Semantic UI", keys: []string{"semanticui", "fomanticui"}, hint: "UI", banner: semanticBanner},
	// The build scripts that come with the sources carry no banner.
	{name: "Semantic UI", keys: []string{"semanticui", "fomanticui"}, hint: "UI", banner: semanticBanner,
		anchors: []string{"src/definitions/globals/site.js", "tasks/config/project/install.js"}, covers: pattern(`^tasks/(?:admin|build|collections|config|docs|rtl)/|^tasks/(?:build|check-install|clean|install|version|watch)\.js$`)},
	{name: "Highcharts", keys: []string{"highcharts", "highsoft"}, hint: "@license High",
		banner: pattern(commentLine + `@license High(?:charts|stock|maps)(?: JS)? v\d`)},
	{name: "the Cordova SQLite plugin", keys: []string{"sqliteplugin", "cordovasqlitestorage", "cordovasqlite", "litehelpers"},
		path: pattern(`(?:^|/)SQLitePlugin\.js$`), body: pattern(`SQLitePluginTransaction = function\([\s\S]*\broot\.sqlitePlugin = \{`)},
	// Its plugins carry the same header, and teams write their own, so only the editor itself is read.
	{name: "Editor.md", keys: []string{"editormd", "pandao"}, hint: "pandao", path: pattern(`(?:^|/)editormd(?:\.amd)?(?:\.min)?\.js$`),
		banner:  pattern(commentLine + `(?:\{@link\s+)?https://github\.com/pandao/editor\.md`),
		anchors: []string{"editormd.js"}, covers: pattern(`^lib/codemirror/`), commentsInChinese: true},
	{name: "CodeMirror", keys: []string{"codemirror"}, hint: "Marijn Haverbeke", path: codeMirrorFile,
		banner: pattern(opening + `CodeMirror(?: v?\d[\d.]*)?, copyright \(c\) by Marijn Haverbeke`)},
	{name: "UEditor", keys: []string{"ueditor", "umeditor", "fex"}, hint: "version", banner: ueditor,
		anchors: []string{"dialogs/internal.js"}, proof: "ueditor.all.min.js", covers: ueditorFiles, commentsInChinese: true},
	{name: "UEditor", keys: []string{"ueditor", "umeditor", "fex"}, hint: "version", banner: ueditor,
		anchors: []string{"dialogs/internal.js"}, proof: "ueditor.all.js", covers: ueditorFiles, commentsInChinese: true},
	{name: "UMeditor", keys: []string{"ueditor", "umeditor", "fex"}, hint: "version", banner: ueditor,
		anchors: []string{"umeditor.js"}, covers: pattern(ueditorFiles.String() + `|^index\.html$`), commentsInChinese: true},
	{name: "KindEditor", keys: []string{"kindeditor", "kindsoft"}, hint: "KindEditor",
		banner: pattern(commentLine + `KindEditor - WYSIWYG`), commentsInChinese: true},
	{name: "Summernote", keys: []string{"summernote"}, hint: "summernote",
		banner: pattern(`(?i)super simple wysiwyg editor[\s\S]{0,80}summernote\.org`)},
	{name: "jQuery", keys: []string{"jquery"}, hint: "jQuery",
		banner: pattern(opening + `(?:jQuery JavaScript Library v\d|jQuery UI[^\n]{0,40}?\d+\.\d+\.\d+[\s\S]{0,80}?jqueryui\.com)`)},
	{name: "bootstrap-select", keys: []string{"bootstrapselect", "snapappointments"},
		path: pattern(`(?:^|/)bootstrap-select(?:\.min)?\.js$`), body: pattern(`\bSelectpicker\.VERSION\s*=\s*['"]\d`)},
	{name: "UPNG.js", keys: []string{"upng", "photopea"},
		path: pattern(`(?:^|/)UPNG(?:\.min)?\.js$`), body: pattern(`(?m)^var UPNG\s*=[\s\S]*\bUPNG\.encode\b`)},
	{name: "RegexAnalyzer", keys: []string{"regexanalyzer"}, hint: "foo123/RegexAnalyzer",
		banner: pattern(commentLine + `https://github\.com/foo123/RegexAnalyzer`)},
	{name: "D3", keys: []string{"d3"},
		path: pattern(`(?:^|/)d3(?:\.v\d+)?(?:\.min)?\.js$`), body: pattern(`\bvar d3\s*=\s*\{\s*version:\s*"\d+\.\d+\.\d+"`)},
	{name: "Slider Revolution", keys: []string{"themepunch", "revslider", "revolutionslider"}, hint: "ThemePunch",
		banner: pattern(commentLine + `@author:?[ \t]+ThemePunch`)},
	{name: "PHPMailer", keys: []string{"phpmailer"}, hint: "PHPMailer",
		banner:  pattern(commentLine + `(?:PHPMailer - PHP email|@package PHPMailer\b)`),
		anchors: []string{"class.phpmailer.php"}, covers: phpmailerFiles},
	{name: "PHPMailer", keys: []string{"phpmailer"}, hint: "PHPMailer",
		banner:  pattern(commentLine + `(?:PHPMailer - PHP email|@package PHPMailer\b)`),
		anchors: []string{"src/PHPMailer.php"}, covers: phpmailerFiles},
	{name: "Django's admin", keys: []string{"django"},
		body:    pattern(`function dismissRelatedLookupPopup\(`),
		anchors: []string{"js/admin/RelatedObjectLookups.js", "js/core.js", "js/SelectFilter2.js"},
		covers:  pattern(`^js/(?:admin/(?:RelatedObjectLookups|DateTimeShortcuts)|SelectBox|SelectFilter2|actions|autocomplete|calendar|cancel|change_form|collapse|core|filters|inlines|jquery\.init|nav_sidebar|popup_response|prepopulate|prepopulate_init|theme|urlify|unusable_password_field)(?:\.[0-9a-f]{12})?\.js$|^(?:js/vendor|css/vendor)/`)},
	{name: "mp4-muxer", keys: []string{"mp4muxer"},
		path: pattern(`(?:^|/)mp4-muxer(?:\.min)?\.m?js$`), body: pattern(`(?m)^var Mp4Muxer = \(\(\) => \{`)},
	{name: "webm-muxer", keys: []string{"webmmuxer"},
		path: pattern(`(?:^|/)webm-muxer(?:\.min)?\.m?js$`), body: pattern(`(?m)^var WebMMuxer = \(\(\) => \{`)},
	// Teams mark the plugins that they write for Smarty as its package too, so the path or the authors have to agree.
	{name: "Smarty", keys: []string{"smarty"}, hint: "Smarty", path: pattern(`(?:^|/)(?:sysplugins|internals)/|(?:^|/)(?:Smarty(?:BC)?|Config_File)\.class\.php$`),
		banner: pattern(commentLine + `@package[ \t]+Smarty\b`)},
	{name: "Smarty", keys: []string{"smarty"}, hint: "Smarty",
		banner: pattern(commentLine + `@package[ \t]+Smarty\b[\s\S]*@author[ \t]+(?:Monte Ohrt|Uwe Tews|Rodney Rehm)`)},
	{name: "WordPress", keys: []string{"wordpress"}, hint: "WordPress", path: pattern(`(?:^|/)wp-(?:includes|admin)/`),
		banner: pattern(commentLine + `@package WordPress\b`)},
	{name: "CakePHP", keys: []string{"cakephp", "cake"}, hint: "CakePHP", path: pattern(`(?i)(?:^|/)(?:lib/Cake|cake/libs)/`),
		banner: pattern(commentLine + `CakePHP\(tm\)`)},
	{name: "PDF.js", keys: []string{"pdfjs"}, hint: "Mozilla Foundation", // Teams edit the viewer page of this product, so only its library is read.
		path:   pattern(`(?i)(?:pdf\.?js[^/]*/(?:.*/)?(?:src|build)/.*|(?:^|/)pdf(?:\.worker)?(?:\.min)?)\.m?js$`),
		banner: pattern(commentLine + `(?:Copyright \d{4} Mozilla Foundation|@licstart)`)},
}

package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestFrameworkFolderGuardPageHasReason(t *testing.T) {
	guard := "<!DOCTYPE html>\n<html>\n<head>\n\t<title>403 Forbidden</title>\n</head>\n<body>\n\n<p>Directory access is forbidden.</p>\n\n</body>\n</html>\n"
	ownPage := "<html>\n<head><title>403 Forbidden</title></head>\n<body><p>Directory access is forbidden.</p><p>Ask your administrator.</p></body>\n</html>\n"
	for _, sample := range []struct {
		page, file string
		explained  bool
	}{{guard, "folder/index.html", true}, {ownPage, "folder/index.html", false}, {guard, "public/403.html", false},
		{strings.Replace(guard, "<body>", `<body onload="show()">`, 1), "folder/index.html", false}} {
		findings := corerules.CheckMarkupInFileSystem(nil, template.TemplateDocument(sample.file, sample.page, template.DialectHTML, nil))
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != sample.explained {
			t.Errorf("want explained=%v for %q, got %v", sample.explained, sample.page, findings)
		}
	}
}

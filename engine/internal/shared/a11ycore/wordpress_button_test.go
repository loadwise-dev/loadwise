package a11ycore

import (
	"strings"
	"testing"
)

func TestWordPressButtonLabel(t *testing.T) {
	const source = `import {createInterpolateElement} from '@wordpress/element';
import {__, sprintf} from '@wordpress/i18n';
function render() {
	return createInterpolateElement(
		sprintf(__('<strong>%(site)s</strong>: <button>Move here</button>'), {site}),
		{strong: <strong />, button: (<button onClick={move} />)}
	);
}`
	for _, sample := range []struct {
		before, after string
		named         bool
	}{
		{"Move here", "Move here", true},
		{"sprintf(__('<strong>%(site)s</strong>: <button>Move here</button>'), {site})", "__('<button>Save</button>')", true},
		{"@wordpress/element", "./element", false},
		{"@wordpress/i18n", "./format", false},
		{"render()", "render(createInterpolateElement)", false},
		{"button:", "other:", false},
		{"Move here", "  ", false},
		{"Move here", "Save</button><button>", false},
		{"<button>Move here</button>", "<button>Save</button><button />", false},
		{"<button>Move here</button>", "<button/><button>Save</button>", false},
		{"Move here", "%(label)s", false},
		{"Move here", "<img/>", false},
	} {
		document := clickDocument(t, "/repo/button.tsx", strings.Replace(source, sample.before, sample.after, 1))
		if len(document.Roots) != 2 || document.Roots[1].TagName != "button" {
			t.Fatal("expected a strong and a button")
		}
		if document.Roots[1].HasOnlyElementChildren == sample.named {
			t.Errorf("with %q: expected named=%t", sample.after, sample.named)
		}
	}
}

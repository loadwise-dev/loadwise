package exposureprototype

import "testing"

func TestHtmlRenderingContext(test *testing.T) {
	html := []string{
		"res.send(render({}));",
		"element.innerHTML = output;",
		"reply.type('text/html');",
		"Handlebars.compile(readFileSync('page.hbs', 'utf8'), { noEscape: true });",
		"transport.sendMail({ html: render(data) });",
		"app.engine('hbs', engine);",
		"app.set('view engine', 'hbs');",
	}
	for _, text := range html {
		if !htmlRenderingContext.Test(text) {
			test.Errorf("%s should show HTML rendering", text)
		}
	}
	plain := []string{
		"run(render({}));",
		"const statement = Handlebars.compile(sql, { noEscape: true });",
		"const body = JSON.stringify(render(payload));",
	}
	for _, text := range plain {
		if htmlRenderingContext.Test(text) {
			test.Errorf("%s should not show HTML rendering", text)
		}
	}
}

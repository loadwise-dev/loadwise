package corerules_test

import "testing"

func TestBlankLanguageReferences(t *testing.T) {
	const html, jsx = "/app/index.html", "/app/Page.tsx"
	for _, example := range []struct {
		page, source     string
		missing, invalid int
	}{
		{html, `<html lang=" "></html>`, 1, 0},
		{html, `<html lang="&#32;"></html>`, 1, 0},
		{html, `<html lang="&#x20;"></html>`, 1, 0},
		{html, `<html lang=" &#9;&nbsp;&ensp;"></html>`, 1, 0},
		{html, `<html lang="&#32"></html>`, 1, 0},
		{html, `<html lang="&amp;#32;"></html>`, 0, 0},
		{html, `<html lang="&unknown;"></html>`, 0, 0},
		{html, `<html lang="en&#95;US"></html>`, 0, 1},
		{html, `<html lang="en&#45;US"></html>`, 0, 0},
		{jsx, `const Page = () => <html lang="&#32;" />`, 1, 0},
		{jsx, `const Page = () => <html lang="&nbsp;&#x20;" />`, 1, 0},
		{jsx, `const Page = () => <html lang="&#32" />`, 0, 0},
		{jsx, `const Page = () => <html lang="&amp;#32;" />`, 0, 0},
		{jsx, `const Page = () => <html lang={"&#32;"} />`, 0, 0},
		{jsx, `const Page = () => <html lang={" "} />`, 1, 0},
		{jsx, `const Page = () => <html lang={locale} />`, 0, 0},
	} {
		files := map[string]string{example.page: example.source}
		missing := countFindings(files, example.page, "a11y-html-missing-lang")
		invalid := countFindings(files, example.page, "a11y-html-invalid-lang")
		if missing != example.missing || invalid != example.invalid {
			t.Errorf("%q: got missing=%d invalid=%d, want missing=%d invalid=%d", example.source, missing, invalid, example.missing, example.invalid)
		}
	}
}

func TestInvalidLanguageInLiteralHTML(t *testing.T) {
	const html, jsx = "/app/index.html", "/app/Page.tsx"
	const ruleID = "a11y-html-invalid-lang"
	for _, example := range []struct {
		page, source string
		want         int
	}{
		{html, `<html lang="en_US"></html>`, 1},
		{html, `<html lang="en&#95;US"></html>`, 1},
		{html, `<html lang="en&#x5F;US"></html>`, 1},
		{html, `<html lang="en&#45;US"></html>`, 0},
		{html, `<html lang="en&#x2D;US"></html>`, 0},
		{html, `<html lang="en&amp;#95;US"></html>`, 0},
		{html, `<html lang="en&unknown;US"></html>`, 0},
		{html, `<html lang="{{ language }}&#95;US"></html>`, 0},
		{jsx, `const Page = () => <html lang={language} />`, 0},
		{jsx, `const Page = () => <html lang="en_US" {...props} />`, 0},
		{jsx, `const Page = () => <html lang="en&#95;US" />`, 1},
		{jsx, `const Page = () => <html lang="en&#x5F;US" />`, 1},
		{jsx, `const Page = () => <html lang="en&#45;US" />`, 0},
		{jsx, `const Page = () => <html lang="en&#95US" />`, 0},
		{jsx, `const Page = () => <html lang="en&#X5F;US" />`, 0},
		{jsx, `const Page = () => <html lang="en&#x5Z;US" />`, 0},
		{jsx, `const Page = () => <html lang="en&#4294967391;US" />`, 0},
		{jsx, `const Page = () => <html lang="en&amp;#95;US" />`, 0},
		{jsx, `const Page = () => <html lang={"en&#95;US"} />`, 0},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.source, got, example.want)
		}
	}
}

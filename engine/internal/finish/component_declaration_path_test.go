package finish

import (
	"slices"
	"testing"
)

func TestDeclarationPathsNameTheCodeOfAComponentScript(t *testing.T) {
	text := "<template>\n  <div />\n</template>\n<script setup lang=\"ts\">\nfunction equalize() {\n  read();\n}\n</script>\n"
	env := testEnv(`C:\repo`)
	env.Sources = memorySources{`C:\repo\Grid.vue`: text}
	read := env.declarationPathReader(map[string]map[float64]bool{`C:\repo\Grid.vue`: {6: true, 2: true}}, []string{`C:\repo\Grid.vue`})
	if got := read(`C:\repo\Grid.vue`, float64(6)); !slices.Equal(got, []string{"equalize"}) {
		t.Errorf("script line: %q", got)
	}
	if got := read(`C:\repo\Grid.vue`, float64(2)); len(got) != 0 {
		t.Errorf("template line: %q", got)
	}
}

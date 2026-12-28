package filesinjection

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestOnlyTfFilesAreTerraformSources(t *testing.T) {
	for file, want := range map[string]bool{
		"main.tf": true, "infra/network.TF": true, `modules\db\rds.tf`: true,
		"prod.tfvars": false, "main.tf.json": false, "terraform.tfstate": false, "notes.tf.md": false,
	} {
		if IsTerraformFile(file) != want {
			t.Errorf("IsTerraformFile(%s) = %v", file, !want)
		}
	}
}

func TestHostileTerraformIsReadInLinearTime(t *testing.T) {
	for _, text := range []string{
		strings.Repeat(`resource "a" "b" {`, 200_000),
		strings.Repeat(`"${`, 400_000),
		"x = [" + strings.Repeat("[", 400_000),
		"<<EOT\n" + strings.Repeat("line\n", 400_000),
		strings.Repeat("/*", 400_000),
		strings.Repeat("a b c d ", 400_000),
	} {
		jsretest.FinishesSoon(t, func() { CheckTerraform(text) })
	}
}

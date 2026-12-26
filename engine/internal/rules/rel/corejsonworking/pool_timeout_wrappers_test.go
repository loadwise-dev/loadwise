package corejsonworking

import "testing"

func TestPoolWrapperGuards(t *testing.T) {
	for _, text := range []string{
		"", "typeorm", "'typeorm'", "\"typeorm\"", "new DataSource()", "DataSourceFactory", "datasource",
		"'drizzle-orm/node-postgres'", "drizzle()", "drizzled", "Drizzle", "DataSource && drizzle",
		"éDataSource", "\xffdrizzle", "driz\xffzle",
	} {
		typeorm, drizzle := poolWrapperMentions(text)
		if typeorm != typeormMentioned.Test(text) || drizzle != drizzleMentioned.Test(text) {
			t.Errorf("poolWrapperMentions(%q) = (%v, %v), differs from the original patterns", text, typeorm, drizzle)
		}
	}
}

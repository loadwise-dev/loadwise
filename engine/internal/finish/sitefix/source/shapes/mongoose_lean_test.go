package shapes

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestMongooseLeanFix(t *testing.T) {
	sourcetest.RunSiteCases(t, "mongoose-missing-lean", Builders()["mongoose-missing-lean"], []sourcetest.SiteCase{
		{
			Name:   "repository already returns a plain object",
			File:   "users.ts",
			Code:   "return repository.findOne(filter);",
			Target: "repository.findOne(filter)",
			Extra:  []jsv.Member{{Key: "confidenceReason", Value: evidence.HydratedProjection}},
		},
		{
			Name:          "simple find",
			File:          "users.ts",
			Code:          "return await User.find({ active: true });\n",
			Target:        "User.find({ active: true })",
			Want:          "return await User.find({ active: true }).lean();\n",
			RequireReview: true,
		},
		{
			Name:          "chained sort and limit",
			File:          "users.ts",
			Code:          "return await User.find({ active: true }).sort({ createdAt: -1 }).limit(10);\n",
			Target:        "User.find({ active: true })",
			Want:          "return await User.find({ active: true }).sort({ createdAt: -1 }).limit(10).lean();\n",
			RequireReview: true,
		},
		{
			Name:          "inserted before exec",
			File:          "users.ts",
			Code:          "return await User.findById(id).select('name').exec();\n",
			Target:        "User.findById(id)",
			Want:          "return await User.findById(id).select('name').lean().exec();\n",
			RequireReview: true,
		},
		{
			Name:   "already has lean",
			File:   "users.ts",
			Code:   "return await User.find({ active: true }).lean();\n",
			Target: "User.find({ active: true })",
		},
		{
			Name:   "contextualReason present",
			File:   "users.ts",
			Code:   "return User.find({ active: true });\n",
			Target: "User.find({ active: true })",
			Extra:  []jsv.Member{{Key: "contextualReason", Value: "The callback supplies a query builder. Check hydration where the query executes."}},
		},
		{
			Name:   "unknown chained method",
			File:   "users.ts",
			Code:   "return await User.find({ active: true }).customHelper();\n",
			Target: "User.find({ active: true })",
		},
	})
}

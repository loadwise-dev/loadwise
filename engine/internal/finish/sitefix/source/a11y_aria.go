package source

import (
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	ordinaryAriaName = regexp.MustCompile(`^aria-[a-z]+$`)
	ordinaryRoleName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z-]*$`)
)

const (
	maxRoleFixDistance = 1
	// shortRoleLength and shortRoleSuggestionDistance are aria-tables.ts closestRoleName's limits.
	shortRoleLength             = 6
	shortRoleSuggestionDistance = 1
)

// closestRoleName is aria-tables.ts closestRoleName: the single valid role within the distance, in UTF-16 edits.
func closestRoleName(misspelled string, maximumDistance int) (string, bool) {
	distance := maximumDistance
	if jskit.Length(misspelled) < shortRoleLength {
		distance = min(maximumDistance, shortRoleSuggestionDistance)
	}
	best, found, tied := "", false, false
	bestDistance := distance + 1
	length := jskit.Length(misspelled)
	for _, candidate := range template.ValidRoleNames.Values() {
		if difference := jskit.Length(candidate) - length; difference > distance || -difference > distance {
			continue
		}
		edits := editDistance(misspelled, candidate)
		if edits > distance {
			continue
		}
		if edits < bestDistance {
			best, found, bestDistance, tied = candidate, true, edits, false
		} else if edits == bestDistance {
			tied = true
		}
	}
	if tied {
		return "", false
	}
	return best, found
}

func editDistance(first string, second string) int {
	firstUnits, secondUnits := utf16.Encode([]rune(first)), utf16.Encode([]rune(second))
	previous := make([]int, len(secondUnits)+1)
	for index := range previous {
		previous[index] = index
	}
	for row := 1; row <= len(firstUnits); row++ {
		current := make([]int, len(secondUnits)+1)
		current[0] = row
		for column := 1; column <= len(secondUnits); column++ {
			cost := 1
			if firstUnits[row-1] == secondUnits[column-1] {
				cost = 0
			}
			current[column] = min(previous[column]+1, current[column-1]+1, previous[column-1]+cost)
		}
		previous = current
	}
	return previous[len(secondUnits)]
}

func roleTypo(input sitefix.Input, initializer *ast.Node) *sitefix.Result {
	quotedRole := textOf(input, initializer)
	role := ""
	if len(quotedRole) >= 2 {
		role = quotedRole[1 : len(quotedRole)-1]
	}
	if quotedRole == "" || quotedRole[0] != quotedRole[len(quotedRole)-1] || role != initializer.Text() ||
		!ordinaryRoleName.MatchString(role) {
		return nil
	}
	normalizedRole := strings.ToLower(role)
	if template.ValidRoleNames.Has(normalizedRole) {
		return nil
	}
	replacement, ok := closestRoleName(normalizedRole, maxRoleFixDistance)
	if !ok || replacement == "" {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{Start: start(input, initializer) + 1, End: initializer.End() - 1, NewText: replacement}},
		Note: "Verify that the " + replacement +
			" role matches the element's behavior, keyboard support and accessible name.",
		RequiresReview: true,
	}
}

// ariaTypo is accessibility/site-fixes/aria-typo.ts.
func ariaTypo(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if input.File == nil || input.File.Source == nil || node == nil || !ast.IsIdentifier(node) ||
		node.Parent == nil || !ast.IsJsxAttribute(node.Parent) || node.Parent.Name() != node {
		return nil
	}
	nodeStart := start(input, node)
	line, character := tsx.ECMALineAndCharacter(input.File.Source, nodeStart)
	findingLine, _ := input.Finding.Int("line")
	findingColumn, _ := input.Finding.Int("column")
	if line+1 != findingLine || character+1 != findingColumn {
		return nil
	}

	attribute := node.Parent
	opening := attribute.Parent.Parent
	if !template.IntrinsicTagPattern.Test(textOf(input, opening.TagName())) {
		return nil
	}

	names := jskit.NewSet[string]()
	for _, sibling := range opening.Attributes().Properties() {
		if !ast.IsJsxAttribute(sibling) {
			return nil
		}
		name := jskit.ToLowerCase(textOf(input, sibling.Name()))
		if names.Has(name) {
			return nil
		}
		names.Add(name)
	}

	typo := textOf(input, node)
	if typo == "role" {
		initializer := attribute.Initializer()
		if initializer == nil || !ast.IsStringLiteral(initializer) {
			return nil
		}
		return roleTypo(input, initializer)
	}
	if !ordinaryAriaName.MatchString(typo) || template.ValidAttributeNames.Has(typo) {
		return nil
	}
	replacement, ok := template.ClosestAttributeName(typo)
	if !ok || replacement == "" {
		return nil
	}
	for _, name := range names.Values() {
		if name == typo || !strings.HasPrefix(name, "aria-") {
			continue
		}
		if other, ok := template.ClosestAttributeName(name); ok && other == replacement {
			return nil
		}
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{{Start: nodeStart, End: node.End(), NewText: replacement}},
		Note:           "Verify that " + replacement + " is the intended ARIA attribute for the existing value.",
		RequiresReview: true,
	}
}

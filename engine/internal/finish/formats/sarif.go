package formats

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// firstSentence is message.match(/^.*?[.!?](?=\s|$)/s)?.[0]: the text up to the first sentence end.
func firstSentence(message string) (string, bool) {
	for index := 0; index < len(message); index++ {
		switch message[index] {
		case '.', '!', '?':
			rest := message[index+1:]
			if next, _ := utf8.DecodeRuneInString(rest); rest == "" || jskit.IsWhitespace(next) {
				return message[:index+1], true
			}
		}
	}
	return "", false
}

// shortDescription is a rule's registered description, or the first sentence of a message, which carries per-site
// detail.
func (r *renderer) shortDescription(pillar, ruleID, message string) string {
	if registered, ok := r.tables.registeredDescription(pillar, ruleID); ok {
		return registered
	}
	if sentence, ok := firstSentence(message); ok {
		return sentence
	}
	return message
}

// setImpact adds the level, tags and severity a rule with a registered impact carries.
func (r *renderer) setImpact(rule *jsv.Object, pillar, ruleID, impact string) {
	level := "warning"
	if r.tables.isContractRule(pillar, ruleID) {
		level = "error"
	}
	rule.Set("defaultConfiguration", object(member("level", level)))
	properties := object(member("impact", impact))
	if pillar == "security" {
		tags := []any{"security"}
		for _, id := range r.tables.rules.SecurityCwe[ruleID] {
			tags = append(tags, "external/cwe/cwe-"+id)
		}
		properties.Set("tags", tags)
	}
	if pillar == "accessibility" {
		if criteria := r.tables.rules.WcagCriteriaByRule[ruleID]; len(criteria) > 0 {
			tags := make([]any, len(criteria))
			for index, criterion := range criteria {
				tags[index] = "wcag-" + criterion
			}
			properties.Set("tags", tags)
		}
	}
	if pillar == "security" {
		if severity, ok := r.tables.SecuritySeverityByImpact[impact]; ok {
			properties.Set("security-severity", severity)
		}
	}
	rule.Set("properties", properties)
}

func (r *renderer) rulesFor(pillar string, findings []*jsv.Object) []any {
	seen := map[string]bool{}
	rules := []any{}
	for _, finding := range findings {
		ruleIDValue := finding.Get("ruleId")
		ruleID := jsString(ruleIDValue)
		if seen[ruleID] {
			continue
		}
		seen[ruleID] = true
		rule := object(
			member("id", ruleIDValue),
			member("shortDescription", text(r.shortDescription(pillar, ruleID, jsString(finding.Get("message"))))),
		)
		if helpURI, ok := r.tables.ruleDocURL(ruleID); ok && helpURI != "" {
			rule.Set("helpUri", helpURI)
		}
		if impact, ok := r.tables.registeredImpact(pillar, ruleID); ok && impact != "" {
			r.setImpact(rule, pillar, ruleID, impact)
		}
		rules = append(rules, rule)
	}
	return rules
}

func (r *renderer) artifactLocation(uriPath string) *jsv.Object {
	parts := strings.Split(uriPath, "/")
	for index, part := range parts {
		parts[index] = jskit.EncodeURIComponent(part)
	}
	return object(member("uri", strings.Join(parts, "/")), member("uriBaseId", r.tables.SourceRootID))
}

// sourceRange adds the end of a region when it does not precede the start; positions of 0 are unknown.
func sourceRange(region *jsv.Object, startLine, startColumn float64, source *jsv.Object) {
	if startLine == 0 {
		return
	}
	endLine := knownPosition(source.Get("endLine"))
	endColumn := knownPosition(source.Get("endColumn"))
	if endLine != 0 && endLine < startLine {
		return
	}
	orderedEndColumn := endLine != 0 && endLine > startLine || startColumn != 0 && endColumn != 0 && endColumn >= startColumn
	if endLine != 0 {
		region.Set("endLine", endLine)
	}
	if endColumn != 0 && orderedEndColumn {
		region.Set("endColumn", endColumn)
	}
}

func (r *renderer) evidenceLocation(repository *repositoryPath, evidence *jsv.Object, message jsv.Value) (*jsv.Object, bool) {
	name, ok := evidence.Get("file").(string)
	if !ok || name == "" || strings.Contains(name, "\x00") {
		return nil, false
	}
	file, ok := repository.filePath(name)
	if !ok {
		return nil, false
	}
	physical := object(member("artifactLocation", r.artifactLocation(file)))
	if startLine := knownPosition(evidence.Get("line")); startLine != 0 {
		startColumn := knownPosition(evidence.Get("column"))
		region := object(member("startLine", startLine))
		if startColumn != 0 {
			region.Set("startColumn", startColumn)
		}
		sourceRange(region, startLine, startColumn, evidence)
		physical.Set("region", region)
	}
	location := object(member("physicalLocation", physical))
	if text, ok := message.(string); ok && text != "" {
		location.Set("message", object(member("text", text)))
	}
	return location, true
}

// evidenceLocations are the locations of the finding's evidence list, each with its own message when withMessage.
func (r *renderer) evidenceLocations(repository *repositoryPath, finding *jsv.Object, list string, withMessage bool) []any {
	items, ok := finding.Array(list)
	if !ok {
		return nil
	}
	var locations []any
	for _, item := range items {
		fields, ok := record(item)
		if !ok {
			continue
		}
		var message jsv.Value = jsv.Undefined
		if withMessage {
			message = fields.Get("message")
		}
		if location, ok := r.evidenceLocation(repository, fields, message); ok {
			locations = append(locations, location)
		}
	}
	return locations
}

func (r *renderer) addEvidence(result *jsv.Object, repository *repositoryPath, finding *jsv.Object) {
	steps := r.evidenceLocations(repository, finding, "trace", false)
	related := r.evidenceLocations(repository, finding, "related", true)
	if len(steps) > 0 {
		locations := make([]any, len(steps))
		for index, location := range steps {
			locations[index] = object(member("location", location), member("executionOrder", float64(index)))
		}
		result.Set("codeFlows", []any{object(member("threadFlows", []any{object(member("locations", locations))}))})
	}
	if len(related) > 0 {
		locations := make([]any, len(related))
		for index, location := range related {
			numbered := location.(*jsv.Object).Clone()
			numbered.Set("id", float64(index+1))
			locations[index] = numbered
		}
		result.Set("relatedLocations", locations)
	}
}

func (r *renderer) replacementFix(fix *verifiedFix) *jsv.Object {
	var uris []string
	byURI := map[string][]verifiedChange{}
	for _, change := range fix.changes {
		uri := change.source.uriPath
		if _, ok := byURI[uri]; !ok {
			uris = append(uris, uri)
		}
		byURI[uri] = append(byURI[uri], change)
	}
	artifactChanges := make([]any, len(uris))
	for index, uri := range uris {
		changes := byURI[uri]
		stableSort(changes, func(left, right verifiedChange) float64 {
			if order := right.startLine - left.startLine; order != 0 {
				return order
			}
			return right.startColumn - left.startColumn
		})
		replacements := make([]any, len(changes))
		for changeIndex, change := range changes {
			replacement := object(member("deletedRegion", object(
				member("startLine", change.startLine),
				member("startColumn", change.startColumn),
				member("endColumn", change.endColumn),
			)))
			if change.inserted != "" {
				replacement.Set("insertedContent", text(change.inserted))
			}
			replacements[changeIndex] = replacement
		}
		artifactChanges[index] = object(member("artifactLocation", r.artifactLocation(uri)), member("replacements", replacements))
	}
	return object(member("description", fix.description), member("artifactChanges", artifactChanges))
}

func (r *renderer) resultFor(pillar string, repository *repositoryPath, lookup *findingFileLookup, finding *jsv.Object, fix *verifiedFix) *jsv.Object {
	file, located := lookup.find(finding.Get("file"))
	properties := object()
	if impact := finding.Get("impactLevel"); jsv.Truthy(impact) {
		properties.Set("impact", impact)
	}
	if confidence := finding.Get("confidence"); jsv.Truthy(confidence) && !jsv.Truthy(finding.Get("contextualReason")) {
		properties.Set("confidence", confidence)
	}
	if located && file.fallback {
		properties.Set("loadwiseLocation", "fallback")
	}
	locations := []any{}
	if located {
		var region *jsv.Object
		if file.fallback {
			region = object(member("startLine", 1.0))
		} else {
			region = object(
				member("startLine", positivePosition(finding.Get("line"))),
				member("startColumn", positivePosition(finding.Get("column"))),
			)
			sourceRange(region, knownPosition(finding.Get("line")), knownPosition(finding.Get("column")), finding)
		}
		locations = append(locations, object(member("physicalLocation", object(
			member("artifactLocation", r.artifactLocation(file.path)),
			member("region", region),
		))))
	}
	result := object(
		member("ruleId", finding.Get("ruleId")),
		member("level", r.findingLevel(pillar, finding)),
		member("message", text(finding.Get("message"))),
		member("locations", locations),
	)
	if id := finding.Get("id"); jsv.Truthy(id) {
		result.Set("partialFingerprints", object(member(r.tables.FingerprintKey, id)))
	}
	if properties.Len() > 0 {
		result.Set("properties", properties)
	}
	r.addEvidence(result, repository, finding)
	if fix != nil {
		result.Set("fixes", []any{r.replacementFix(fix)})
	}
	return result
}

// invocationsFor marks a run with skipped files as unsuccessful and names each file; a batched config is only a
// caveat on cross-file findings, so it stays a successful run with a note.
func (r *renderer) invocationsFor(run *jsv.Object, repository *repositoryPath, entry Entry) {
	skipped := entry.skippedFileNotes()
	var batched []any
	if entry.Report != nil {
		batched, _ = entry.Report.Array("batchedConfigs")
	}
	incomplete := entry.coverageStatus() == "incomplete"
	if len(skipped) == 0 && len(batched) == 0 && !incomplete {
		return
	}
	notifications := []any{}
	for _, note := range skipped {
		location, located := repository.filePath(note.file)
		message := note.reason
		if jsv.Truthy(note.file) {
			where := jsString(note.file)
			if located {
				where = location
			}
			message = "Skipped " + where + ": " + jsString(note.reason)
		}
		notification := object(member("level", "error"), member("message", text(message)))
		if located {
			notification.Set("locations", []any{object(member("physicalLocation", object(
				member("artifactLocation", r.artifactLocation(location)),
			)))})
		}
		notifications = append(notifications, notification)
	}
	for _, item := range batched {
		config, batches := jsv.Undefined, jsv.Undefined
		if fields, ok := record(item); ok {
			config, batches = fields.Get("config"), fields.Get("batches")
		}
		notifications = append(notifications, object(member("level", "note"), member("message", text(
			jsString(config)+": analysed in "+jsString(batches)+" batches to fit memory; cross-file findings between batches may be missing.",
		))))
	}
	if incomplete {
		notifications = append(notifications, object(member("level", "error"), member("message", text(r.incompleteReason(entry)))))
	}
	run.Set("invocations", []any{object(
		member("executionSuccessful", !incomplete && len(skipped) == 0),
		member("toolExecutionNotifications", notifications),
	)})
}

func (r *renderer) runFor(entry Entry, repository *repositoryPath, fixes []*verifiedFix) *jsv.Object {
	findings := entry.findings()
	var artifactURIs []string
	artifacts := map[string]*jsv.Object{}
	for _, fix := range fixes {
		if fix == nil {
			continue
		}
		for _, change := range fix.changes {
			uri := change.source.uriPath
			if _, ok := artifacts[uri]; ok {
				continue
			}
			artifactURIs = append(artifactURIs, uri)
			artifacts[uri] = object(
				member("location", r.artifactLocation(uri)),
				member("encoding", "UTF-8"),
				member("hashes", object(member("sha-256", change.source.sha256))),
			)
		}
	}
	// Findings can be relative to the caller's cwd even when this scan only covers a package.
	scanRoot := r.resolve(entry.repositoryDirectory())
	scope := repository.of(scanRoot)
	lookup := r.findingFileFor(repository, scanRoot)
	category := "loadwise/" + entry.Pillar + "/"
	if scope != "" {
		parts := strings.Split(scope, "/")
		for index, part := range parts {
			parts[index] = jskit.EncodeURIComponent(part)
		}
		category = "loadwise/" + entry.Pillar + "/" + strings.Join(parts, "/") + "/"
	}
	run := object(
		member("columnKind", "utf16CodeUnits"),
		member("tool", object(member("driver", object(
			member("name", "loadwise"),
			member("version", r.tables.ToolVersion),
			member("informationUri", r.tables.RepositoryURL),
			member("rules", r.rulesFor(entry.Pillar, findings)),
		)))),
		member("automationDetails", object(member("id", category))),
		member("originalUriBaseIds", object(member(r.tables.SourceRootID, object(
			member("description", text("Root of the checked repository or project.")),
		)))),
	)
	if len(artifactURIs) > 0 {
		list := make([]any, len(artifactURIs))
		for index, uri := range artifactURIs {
			list[index] = artifacts[uri]
		}
		run.Set("artifacts", list)
	}
	results := make([]any, len(findings))
	for index, finding := range findings {
		var fix *verifiedFix
		if index < len(fixes) {
			fix = fixes[index]
		}
		results[index] = r.resultFor(entry.Pillar, repository, lookup, finding, fix)
	}
	run.Set("results", results)
	r.invocationsFor(run, repository, entry)
	return run
}

func (r *renderer) formatSarif(entries []Entry) string {
	verification := newFixVerification()
	type prepared struct {
		entry      Entry
		repository *repositoryPath
		proposals  []fixProposal
	}
	var runs []prepared
	for _, entry := range entries {
		if entry.Report == nil && entry.coverageStatus() != "incomplete" {
			continue
		}
		repository := r.repositoryPathFor(entry.Root, entry.RepositoryDirectory)
		item := prepared{entry: entry, repository: repository}
		if entry.Report != nil {
			item.proposals = r.proposeFixes(entry, repository, verification)
		}
		runs = append(runs, item)
	}
	// With incomplete source coverage, a conflict with an unchecked proposal cannot be ruled out.
	var conflicts map[*verifiedFix]bool
	if !verification.incomplete {
		var all []fixProposal
		for _, item := range runs {
			all = append(all, item.proposals...)
		}
		conflicts = r.conflictingFixes(all)
	}
	sarifRuns := make([]any, len(runs))
	for index, item := range runs {
		fixes := make([]*verifiedFix, len(item.proposals))
		for proposalIndex, proposal := range item.proposals {
			if proposal.fix != nil && conflicts != nil && !conflicts[proposal.fix] {
				fixes[proposalIndex] = proposal.fix
			}
		}
		sarifRuns[index] = r.runFor(item.entry, item.repository, fixes)
	}
	return jsv.MustStringify(object(
		member("version", "2.1.0"),
		member("$schema", r.tables.SarifSchema),
		member("runs", sarifRuns),
	), 2)
}

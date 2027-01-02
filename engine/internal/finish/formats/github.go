package formats

import (
	"math"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

var (
	dataEscaper     = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	propertyEscaper = strings.NewReplacer(":", "%3A", ",", "%2C")
)

// escapeData escapes a workflow command message.
func escapeData(text string) string { return dataEscaper.Replace(text) }

// escapeProperty escapes a workflow command property, which also cannot hold ":" or ",".
func escapeProperty(text string) string {
	return propertyEscaper.Replace(escapeData(text))
}

type annotation struct {
	level string
	rank  float64
	// Resolving a source location may touch disk. Only do it for visible annotations.
	command func() string
}

func (r *renderer) annotationPosition(lookup *findingFileLookup, finding *jsv.Object) []string {
	file, ok := lookup.find(finding.Get("file"))
	if !ok {
		return nil
	}
	if file.fallback {
		return []string{"file=" + escapeProperty(file.path), "line=1"}
	}
	return []string{
		"file=" + escapeProperty(file.path),
		"line=" + jskit.NumberToString(positivePosition(finding.Get("line"))),
		"col=" + jskit.NumberToString(positivePosition(finding.Get("column"))),
	}
}

func (r *renderer) impactRankOf(finding *jsv.Object) float64 {
	impact := finding.Get("impactLevel")
	if !jsv.Truthy(impact) {
		return r.tables.UnrankedImpact
	}
	if rank, ok := r.tables.ImpactRank[jsString(impact)]; ok {
		return rank
	}
	return math.NaN()
}

func (r *renderer) annotation(pillar string, lookup *findingFileLookup, finding *jsv.Object) annotation {
	level := r.findingLevel(pillar, finding)
	return annotation{
		level: level,
		rank:  r.impactRankOf(finding),
		command: func() string {
			properties := append(r.annotationPosition(lookup, finding), "title="+escapeProperty(jsString(finding.Get("ruleId"))))
			return "::" + r.tables.CommandNames[level] + " " + strings.Join(properties, ",") + "::" + escapeData(jsString(finding.Get("message")))
		},
	}
}

func (r *renderer) skippedFileAnnotation(repository *repositoryPath, skipped skippedFileNote) annotation {
	return annotation{
		level: "warning",
		rank:  r.tables.UnrankedImpact,
		command: func() string {
			property := ""
			if location, ok := repository.filePath(skipped.file); ok {
				property = "file=" + escapeProperty(location) + ","
			}
			return "::warning " + property + "title=skipped-file::" + escapeData(jsString(skipped.reason))
		},
	}
}

// omittedNotice counts the annotations GitHub would not show.
func (r *renderer) omittedNotice(omitted int) string {
	noun := "annotations are"
	if omitted == 1 {
		noun = "annotation is"
	}
	return "::notice title=loadwise::" + escapeData(strconv.Itoa(omitted)+" more "+noun+" not shown (GitHub displays at most "+
		strconv.Itoa(r.tables.MaxAnnotationsPerLevel)+" per level). "+
		"For the full report, repeat the scan in the CLI with the same filters and comparison base, choosing --format json instead of --format github.")
}

func keepHighestImpact(ranked []annotation, limits map[string]int) []annotation {
	shown := map[string]int{}
	var kept []annotation
	for _, item := range ranked {
		count := shown[item.level]
		shown[item.level]++
		if count < limits[item.level] {
			kept = append(kept, item)
		}
	}
	return kept
}

// limitAnnotations keeps the highest-impact annotations GitHub shows per level (at most 10 each) and counts the rest
// in a closing notice, which takes a note slot when notes were cut.
func (r *renderer) limitAnnotations(ranked []annotation) []string {
	stableSort(ranked, func(left, right annotation) float64 { return right.rank - left.rank })
	limit := r.tables.MaxAnnotationsPerLevel
	kept := keepHighestImpact(ranked, map[string]int{"error": limit, "warning": limit, "note": limit})
	commands := func(items []annotation) []string {
		lines := make([]string, len(items))
		for index, item := range items {
			lines[index] = item.command()
		}
		return lines
	}
	if len(kept) == len(ranked) {
		return commands(kept)
	}
	notes := 0
	for _, item := range kept {
		if item.level == "note" {
			notes++
		}
	}
	if notes == limit {
		kept = keepHighestImpact(ranked, map[string]int{"error": limit, "warning": limit, "note": limit - 1})
	}
	return append(commands(kept), r.omittedNotice(len(ranked)-len(kept)))
}

func (r *renderer) formatGithub(entries []Entry) string {
	var annotations []annotation
	for _, entry := range entries {
		if entry.coverageStatus() == "incomplete" {
			annotations = append(annotations, annotation{
				level: "warning",
				rank:  math.Inf(1),
				command: func() string {
					return "::warning title=loadwise::" + escapeData(entry.Pillar+": "+r.incompleteReason(entry))
				},
			})
		}
		if entry.Report == nil {
			continue
		}
		repository := r.repositoryPathFor(entry.Root, entry.RepositoryDirectory)
		lookup := r.findingFileFor(repository, entry.repositoryDirectory())
		for _, finding := range entry.findings() {
			annotations = append(annotations, r.annotation(entry.Pillar, lookup, finding))
		}
		for _, skipped := range entry.skippedFileNotes() {
			annotations = append(annotations, r.skippedFileAnnotation(repository, skipped))
		}
	}
	return strings.Join(r.limitAnnotations(annotations), "\n")
}

package depscan

// CVSS scores: v2 by FIRST's base equation, v3 and v4 as @turingpointde/cvss.js computes them. Products that feed a sum
// are converted with float64() so that no platform fuses them, which would round differently than JavaScript.

import (
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// cvssWeight is a metric value's number; changed differs only for privileges required in a changed scope.
type cvssWeight struct{ unchanged, changed float64 }

type cvssMetric struct {
	mandatory bool
	values    map[string]cvssWeight
}

var (
	v2AccessVector     = map[string]float64{"L": 0.395, "A": 0.646, "N": 1}
	v2AccessComplexity = map[string]float64{"H": 0.35, "M": 0.61, "L": 0.71}
	v2Authentication   = map[string]float64{"M": 0.45, "S": 0.56, "N": 0.704}
	v2ImpactWeight     = map[string]float64{"N": 0, "P": 0.275, "C": 0.66}
	v2BaseMetric       = regexp.MustCompile(`^(?:AV|AC|Au|C|I|A):[A-Z]$`)
	v2OptionalMetric   = regexp.MustCompile(`^(?:E:(?:ND|U|POC|F|H)|RL:(?:ND|OF|TF|W|U)|RC:(?:ND|UC|UR|C)|CDP:(?:ND|N|L|LM|MH|H)|TD:(?:ND|N|L|M|H)|[CIA]R:(?:ND|L|M|H))$`)
	v3Prefix           = regexp.MustCompile(`^CVSS:3\.[01]/`)
)

func v2BaseScore(vector string) (float64, bool) {
	body := vector
	if len(body) >= 1 && strings.HasPrefix(body, "(") && strings.HasSuffix(body, ")") {
		body = ""
		if len(vector) >= 2 {
			body = vector[1 : len(vector)-1]
		}
	}
	metrics := map[string]string{}
	for _, metric := range strings.Split(strings.TrimPrefix(body, "CVSS:2.0/"), "/") {
		if !v2BaseMetric.MatchString(metric) && !v2OptionalMetric.MatchString(metric) {
			return 0, false
		}
		key, value, _ := strings.Cut(metric, ":")
		if _, seen := metrics[key]; seen {
			return 0, false
		}
		metrics[key] = value
	}
	complete := true
	weight := func(name string, weights map[string]float64) float64 {
		value, found := weights[metrics[name]]
		complete = complete && found
		return value
	}
	exploitability := 20 * weight("AV", v2AccessVector) * weight("AC", v2AccessComplexity) * weight("Au", v2Authentication)
	impact := 10.41 * (1 - float64((1-weight("C", v2ImpactWeight))*(1-weight("I", v2ImpactWeight))*(1-weight("A", v2ImpactWeight))))
	if !complete {
		return 0, false
	}
	if metrics["C"] == "N" && metrics["I"] == "N" && metrics["A"] == "N" {
		return 0, true
	}
	score := (float64(0.6*impact) + float64(0.4*exploitability) - 1.5) * 1.176
	return jskit.Round(score*10) / 10, true
}

// cvssScore scores a vector whose version is the one its OSV severity type declares.
func cvssScore(kind, vector string) (float64, bool) {
	if kind == "CVSS_V2" {
		return v2BaseScore(vector)
	}
	v3 := kind == "CVSS_V3" && v3Prefix.MatchString(vector)
	v4 := kind == "CVSS_V4" && strings.HasPrefix(vector, "CVSS:4.0/")
	switch {
	case v3 && validVector(vector, cvss3Metrics):
		return v3Score(vector), true
	case v4 && validVector(vector, cvss4Metrics):
		return v4Score(vector)
	}
	return 0, false
}

// validVector is isVectorValid: every part after the version names a known metric value once, and every mandatory
// metric is there.
func validVector(vector string, metrics map[string]cvssMetric) bool {
	parts := strings.Split(vector, "/")
	if len(parts) < 2 {
		return false
	}
	seen := map[string]bool{}
	mandatory := 0
	for _, part := range parts[1:] {
		name, value, found := strings.Cut(part, ":")
		if !found || name == "" {
			return false
		}
		metric, known := metrics[name]
		if _, listed := metric.values[value]; !known || !listed || seen[name] {
			return false
		}
		seen[name] = true
		if metric.mandatory {
			mandatory++
		}
	}
	for _, metric := range metrics {
		if metric.mandatory {
			mandatory--
		}
	}
	return mandatory == 0
}

// vectorValues are a vector's metrics; one it does not name reads as "X".
type vectorValues map[string]string

func valuesOf(vector string) vectorValues {
	values := vectorValues{}
	for _, entry := range strings.Split(vector, "/") {
		if name, value, found := strings.Cut(entry, ":"); found && name != "" {
			values[name] = value
		}
	}
	return values
}

func (values vectorValues) get(name string) string {
	if value, found := values[name]; found {
		return value
	}
	return "X"
}

func v3Score(vector string) float64 {
	values := valuesOf(vector)
	weight := func(name string) cvssWeight { return cvss3Metrics[name].values[values.get(name)] }
	changed := values.get("S") == "C"
	base := 1 - float64((1-weight("C").unchanged)*(1-weight("I").unchanged)*(1-weight("A").unchanged))
	impact := 6.42 * base
	if changed {
		impact = float64(7.52*(base-0.029)) - float64(3.25*math.Pow(base-0.02, 15))
	}
	if impact <= 0 {
		return 0
	}
	privileges := weight("PR").unchanged
	if changed {
		privileges = weight("PR").changed
	}
	exploitability := 8.22 * weight("AV").unchanged * weight("AC").unchanged * privileges * weight("UI").unchanged
	total := float64(impact) + float64(exploitability)
	if changed {
		total = 1.08 * total
	}
	total = math.Min(total, 10)
	if strings.HasPrefix(vector, "CVSS:3.0/") {
		return math.Ceil(total*10) / 10
	}
	scaled := jskit.Round(total * 100000)
	if math.Mod(scaled, 10000) == 0 {
		return scaled / 100000
	}
	return (math.Floor(scaled/10000) + 1) / 10
}

// v4MaxVectors are maxComposed: the highest severity vectors of each level of each equivalence class.
var (
	v4MaxEQ1    = [][]string{{"AV:N/PR:N/UI:N/"}, {"AV:A/PR:N/UI:N/", "AV:N/PR:L/UI:N/", "AV:N/PR:N/UI:P/"}, {"AV:P/PR:N/UI:N/", "AV:A/PR:L/UI:P/"}}
	v4MaxEQ2    = [][]string{{"AC:L/AT:N/"}, {"AC:H/AT:N/", "AC:L/AT:P/"}}
	v4MaxEQ3EQ6 = [3][2][]string{
		{{"VC:H/VI:H/VA:H/CR:H/IR:H/AR:H/"}, {"VC:H/VI:H/VA:L/CR:M/IR:M/AR:H/", "VC:H/VI:H/VA:H/CR:M/IR:M/AR:M/"}},
		{{"VC:L/VI:H/VA:H/CR:H/IR:H/AR:H/", "VC:H/VI:L/VA:H/CR:H/IR:H/AR:H/"},
			{"VC:L/VI:H/VA:L/CR:H/IR:M/AR:H/", "VC:L/VI:H/VA:H/CR:H/IR:M/AR:M/", "VC:H/VI:L/VA:H/CR:M/IR:H/AR:M/",
				"VC:H/VI:L/VA:L/CR:M/IR:H/AR:H/", "VC:L/VI:L/VA:H/CR:H/IR:H/AR:M/"}},
		{nil, {"VC:L/VI:L/VA:L/CR:H/IR:H/AR:H/"}},
	}
	v4MaxEQ4 = [][]string{{"SC:H/SI:S/SA:S/"}, {"SC:H/SI:H/SA:H/"}, {"SC:L/SI:L/SA:L/"}}
	v4MaxEQ5 = [][]string{{"E:A/"}, {"E:P/"}, {"E:U/"}}

	v4DepthEQ1    = []float64{1, 4, 5}
	v4DepthEQ2    = []float64{1, 2}
	v4DepthEQ3EQ6 = [3][2]float64{{7, 6}, {8, 8}, {0, 10}}
	v4DepthEQ4    = []float64{6, 5, 4}
)

// v4Distances are the metrics whose distance from the highest severity vector counts.
var v4Distances = []string{"AV", "PR", "UI", "AC", "AT", "VC", "VI", "VA", "SC", "SI", "SA", "CR", "IR", "AR"}

type v4Parsed struct {
	abbr   string
	weight float64
}

// v4Metric is parseMetric: the metric's value after its worst-case default and its modified metric.
func v4Metric(name string, values vectorValues) v4Parsed {
	value := values.get(name)
	switch name {
	case "E":
		if value == "X" {
			value = "A"
		}
	case "CR", "IR", "AR":
		if value == "X" {
			value = "H"
		}
	default:
		if modified := values.get("M" + name); modified != "X" {
			value = modified
		}
	}
	weight, listed := cvss4Metrics[name].values[value]
	if !listed {
		value = ""
	}
	return v4Parsed{abbr: value, weight: weight.unchanged}
}

// v4Levels are the equivalence class levels of the parsed metrics.
func v4Levels(metrics map[string]v4Parsed) (levels [6]int) {
	is := func(name, value string) bool { return metrics[name].abbr == value }
	switch {
	case is("AV", "P") || !(is("AV", "N") || is("PR", "N") || is("UI", "N")):
		levels[0] = 2
	case !(is("AV", "N") && is("PR", "N") && is("UI", "N")):
		levels[0] = 1
	}
	if !(is("AC", "L") && is("AT", "N")) {
		levels[1] = 1
	}
	switch {
	case is("VC", "H") && is("VI", "H"):
	case is("VC", "H") || is("VI", "H") || is("VA", "H"):
		levels[2] = 1
	default:
		levels[2] = 2
	}
	switch {
	case is("MSI", "S") || is("MSA", "S"):
	case is("SC", "H") || is("SI", "H") || is("SA", "H"):
		levels[3] = 1
	default:
		levels[3] = 2
	}
	switch metrics["E"].abbr {
	case "P":
		levels[4] = 1
	case "U":
		levels[4] = 2
	}
	required := func(requirement, impact string) bool {
		return (is(requirement, "H") || is(requirement, "X")) && is(impact, "H")
	}
	if !required("CR", "VC") && !required("IR", "VI") && !required("AR", "VA") {
		levels[5] = 1
	}
	return levels
}

func v4MacroScore(levels [6]int) float64 {
	key := make([]byte, len(levels))
	for index, level := range levels {
		key[index] = byte('0' + level)
	}
	if score, found := cvss4Scores[string(key)]; found {
		return score
	}
	return math.NaN()
}

// v4LowerEQ3EQ6 is eq3eq6CalculateLowerMacroVector.
func v4LowerEQ3EQ6(levels [6]int) float64 {
	lower := func(eq3, eq6 int) float64 {
		next := levels
		next[2] += eq3
		next[5] += eq6
		return v4MacroScore(next)
	}
	eq3, eq6 := levels[2], levels[5]
	switch {
	case eq3 == 1 && eq6 == 1, eq3 == 0 && eq6 == 1:
		return lower(1, 0)
	case eq3 == 1 && eq6 == 0:
		return lower(0, 1)
	case eq3 == 0 && eq6 == 0:
		left, right := lower(0, 1), lower(1, 0)
		if left > right {
			return left
		}
		return right
	}
	return lower(1, 1)
}

// v4Distance is the severity distance from the first highest severity vector that is at least as severe.
func v4Distance(metrics map[string]v4Parsed, levels [6]int) map[string]float64 {
	for _, eq1 := range v4MaxEQ1[levels[0]] {
		for _, eq2 := range v4MaxEQ2[levels[1]] {
			if distance := v4DistanceBelow(metrics, "CVSS:4.0/"+eq1+eq2, levels); distance != nil {
				return distance
			}
		}
	}
	return nil
}

// v4DistanceBelow is v4Distance over the highest vectors that start with the EQ1 and EQ2 metrics of prefix.
func v4DistanceBelow(metrics map[string]v4Parsed, prefix string, levels [6]int) map[string]float64 {
	for _, eq36 := range v4MaxEQ3EQ6[levels[2]][levels[5]] {
		for _, eq4 := range v4MaxEQ4[levels[3]] {
			if distance := v4DistanceAmong(metrics, prefix+eq36+eq4, v4MaxEQ5[levels[4]]); distance != nil {
				return distance
			}
		}
	}
	return nil
}

func v4DistanceAmong(metrics map[string]v4Parsed, prefix string, endings []string) map[string]float64 {
	for _, eq5 := range endings {
		if distance := v4DistanceFrom(metrics, prefix+eq5); distance != nil {
			return distance
		}
	}
	return nil
}

// v4DistanceFrom is nil when the metrics are more severe than the highest vector in any distance.
func v4DistanceFrom(metrics map[string]v4Parsed, vector string) map[string]float64 {
	highest := valuesOf(vector)
	distance := map[string]float64{}
	for _, name := range v4Distances {
		distance[name] = metrics[name].weight - v4Metric(name, highest).weight
		if distance[name] < 0 {
			return nil
		}
	}
	return distance
}

func v4Score(vector string) (float64, bool) {
	values := valuesOf(vector)
	noImpact := true
	for _, name := range []string{"VC", "VI", "VA", "SC", "SI", "SA"} {
		noImpact = noImpact && values.get(name) == "N"
	}
	if noImpact {
		return 0, true
	}
	metrics := map[string]v4Parsed{}
	for _, name := range append([]string{"MSI", "MSA", "E"}, v4Distances...) {
		metrics[name] = v4Metric(name, values)
	}
	levels := v4Levels(metrics)
	current := v4MacroScore(levels)
	distance := v4Distance(metrics, levels)
	sum := func(names ...string) (total float64) {
		for _, name := range names {
			total += distance[name]
		}
		return total
	}
	lowered := func(index int) float64 {
		next := levels
		next[index]++
		return v4MacroScore(next)
	}
	const step = 0.1
	count, total := 0, 0.0
	for _, class := range []struct{ available, distance, depth float64 }{
		{current - lowered(0), sum("AV", "PR", "UI"), v4DepthEQ1[levels[0]]},
		{current - lowered(1), sum("AC", "AT"), v4DepthEQ2[levels[1]]},
		{current - v4LowerEQ3EQ6(levels), sum("VC", "VI", "VA", "CR", "IR", "AR"), v4DepthEQ3EQ6[levels[2]][levels[5]]},
		{current - lowered(3), sum("SC", "SI", "SA"), v4DepthEQ4[levels[3]]},
		{current - lowered(4), 0, 1},
	} {
		if math.IsNaN(class.available) {
			continue
		}
		count++
		depth := float64(class.depth * step)
		total += float64(class.available * (class.distance / depth))
	}
	score := current - total/float64(count)
	if score < 0 {
		score = 0
	}
	if score > 10 {
		score = 10
	}
	if math.IsNaN(score) {
		return score, true
	}
	rounded, _ := jskit.ToNumber(jskit.ToFixed(score, 1))
	return rounded, true
}

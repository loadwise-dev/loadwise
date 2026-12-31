package workspace

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// Child is one checker process `loadwise check` starts (lib/shared/reporting/pillars.ts), or a checker it reports as
// not applicable without starting one.
type Child struct {
	// Pillars are the checkers whose reports the child prints, in report order.
	Pillars []string
	// Argv follows `loadwise`; empty for a checker that does not run.
	Argv []string
	// NotApplicable is the reason a checker was skipped, such as "no-frontend-sources".
	NotApplicable string
}

// CheckFlags are the `loadwise check` options that reach the checkers.
type CheckFlags struct {
	// LoadwiseConfig is the settings file the checkers load; "" when the project has none.
	LoadwiseConfig    string
	Baseline          string
	Text              bool
	IncludeContextual bool
	Staged            bool
	ChangedSince      *string
	FailOn            string
	MinImpact         string
	Online            bool
	// SkipHiddenRules is skipsHiddenRules of check.ts, which the caller decides.
	SkipHiddenRules bool
	// Ignored are the --ignore rule ids as given; Ignore are those each pillar accepts, by pillar name.
	Ignored []string
	Ignore  map[string][]string
}

var pillarOrder = []string{"perf", "rel", "maint", "sec", "a11y"}

func isSourcePillar(name string) bool { return name != "maint" }

// optionArguments is lib/shared/system/shell-argument.ts optionArguments.
func optionArguments(flag string, value string) []string {
	if strings.HasPrefix(value, "-") {
		return []string{flag + "=" + value}
	}
	return []string{flag, value}
}

func directoryArgument(directory string) string {
	if strings.HasPrefix(directory, "-") {
		return "./" + directory
	}
	return directory
}

func (p *planner) sharedArgs() []string {
	flags := p.options.Flags
	args := []string{}
	if flags.LoadwiseConfig != "" {
		args = append(args, "--loadwise-config", flags.LoadwiseConfig)
	}
	if flags.Baseline != "" {
		args = append(args, "--baseline="+flags.Baseline)
	}
	if !flags.Text {
		args = append(args, "--json")
	}
	if flags.IncludeContextual {
		args = append(args, "--include-contextual")
	}
	if flags.Staged {
		args = append(args, "--staged")
	}
	if flags.ChangedSince != nil {
		args = append(args, optionArguments("--changed-since", *flags.ChangedSince)...)
	}
	if flags.FailOn != "" {
		args = append(args, "--fail-on", flags.FailOn)
	}
	if flags.MinImpact != "" {
		args = append(args, "--min-impact", flags.MinImpact)
	}
	return args
}

func (p *planner) pillarFlags(pillar string) []string {
	flags := p.sharedArgs()
	for _, ruleID := range p.options.Flags.Ignore[pillar] {
		flags = append(flags, optionArguments("--ignore", ruleID)...)
	}
	if pillar != "maint" && p.options.Flags.SkipHiddenRules {
		flags = append(flags, "--skip-hidden-rules")
	}
	return flags
}

func (p *planner) contractFlags() []string {
	flags := p.options.Flags
	if flags.ChangedSince == nil || *flags.ChangedSince == "" {
		return nil
	}
	args := optionArguments("--changed-since", *flags.ChangedSince)
	if !flags.Text {
		args = append(args, "--json")
	}
	if flags.LoadwiseConfig != "" {
		args = append(args, "--loadwise-config", flags.LoadwiseConfig)
	}
	if flags.MinImpact != "" {
		args = append(args, "--min-impact", flags.MinImpact)
	}
	for _, ruleID := range flags.Ignored {
		args = append(args, optionArguments("--ignore", ruleID)...)
	}
	for _, selector := range p.options.Workspaces {
		args = append(args, optionArguments("--workspace", selector)...)
	}
	return args
}

func (p *planner) workspaceArguments() []string {
	args := []string{}
	for _, selector := range p.options.Workspaces {
		args = append(args, optionArguments("--workspace", selector)...)
	}
	return args
}

// checkRelative is the `relative` of check.ts scanCheck: the folder from the real working directory.
func (p *planner) checkRelative(target string) string {
	if relative := relativePosix(p.fs.realTarget(p.cwd, 0), p.fs.realTarget(target, 0)); relative != "" {
		return relative
	}
	return "."
}

var configFlag = regexp.MustCompile(`^--(?:loadwise-config|policy)(?:=|$)`)

func (p *planner) hasConventionalSources(directory string, flags []string) bool {
	return !slices.ContainsFunc(flags, configFlag.MatchString) && p.hasInferredSources(directory)
}

// hasSourceConfig is the condition under which a source checker runs on its folder's programs.
func (p *planner) hasSourceConfig(directory string, flags []string) bool {
	return len(p.options.Workspaces) > 0 || p.projectConfig(directory, nil) != "" || p.hasWorkspaceSources(directory) ||
		p.hasConventionalSources(directory, flags) || p.configlessSources(directory) != nil || p.coveringConfig(directory) != ""
}

func (p *planner) checkerArgv(command string, directory string, flags []string, extra ...string) []string {
	argv := []string{command, "-p", directoryArgument(p.checkRelative(directory))}
	argv = append(argv, p.workspaceArguments()...)
	argv = append(argv, flags...)
	return append(argv, extra...)
}

var reportNames = map[string]string{
	"perf": "performance", "rel": "reliability", "maint": "maintainability", "sec": "security", "a11y": "accessibility",
}

// titleList is checker-names.ts titleList: "performance, reliability and security".
func titleList(names []string) string {
	titles := make([]string, len(names))
	for index, name := range names {
		titles[index] = reportNames[name]
	}
	if len(titles) < 2 {
		return strings.Join(titles, "")
	}
	return strings.Join(titles[:len(titles)-1], ", ") + " and " + titles[len(titles)-1]
}

func (p *planner) noFrontend(directory string) Child {
	p.childNote("Note: no frontend sources (JSX, HTML, Vue, Svelte or Angular templates) in " + directory + "; skipped the accessibility checker.")
	return Child{Pillars: []string{"a11y"}, NotApplicable: "no-frontend-sources"}
}

func (p *planner) contractsChild() *Child {
	flags := p.contractFlags()
	if flags == nil {
		return nil
	}
	return &Child{Pillars: []string{"rel"}, Argv: append(append([]string{"rel", "contracts"}, flags...), "--report-root", p.cwd)}
}

func (p *planner) fileSecurity(directory string) *Child {
	online := p.options.Flags.Online
	if p.options.HasInfrastructureFiles != nil && p.options.HasInfrastructureFiles(directory) {
		extra := []string{}
		if online {
			extra = append(extra, "--online")
		}
		return &Child{Pillars: []string{"sec"}, Argv: p.checkerArgv("sec", directory, p.pillarFlags("sec"), extra...)}
	}
	if !online {
		return nil
	}
	flags := p.pillarFlags("sec")
	dependencyFlags := []string{}
	for index := 0; index < len(flags); index++ {
		if flags[index] == "--staged" || flags[index] == "--skip-hidden-rules" || strings.HasPrefix(flags[index], "--changed-since=") {
			continue
		}
		if flags[index] == "--changed-since" {
			index++
			continue
		}
		dependencyFlags = append(dependencyFlags, flags[index])
	}
	argv := append([]string{"sec", "deps", "--online", directoryArgument(p.checkRelative(directory))}, dependencyFlags...)
	return &Child{Pillars: []string{"sec"}, Argv: argv}
}

// sourceChild is runSourceChecker of pillars.ts for perf, rel or a11y run alone.
func (p *planner) sourceChild(command string, directory string) *Child {
	flags := p.pillarFlags(command)
	if p.hasSourceConfig(directory, flags) || command == "perf" && p.mayHavePerfMarkup(directory) {
		return &Child{Pillars: []string{command}, Argv: p.checkerArgv(command, directory, flags)}
	}
	p.noteUnreadableFolders(directory)
	p.childNote("Note: no tsconfig.json or jsconfig.json in " + directory + p.missingSourcesDetail(directory) +
		"; skipped the " + titleList([]string{command}) + " checker.")
	return nil
}

// planChildren is runPillars of pillars.ts: the children `loadwise check` starts, in report order of their first
// pillar. sourceCommands is the commands of the source child whose discovery Discover replays, if any: the shared
// child's, else those of the only source checker that reads source files.
func (p *planner) planChildren(directory string, selected []string) (children []Child, sourceCommands []string) {
	sources := []string{}
	for _, pillar := range selected {
		if isSourcePillar(pillar) {
			sources = append(sources, pillar)
		}
	}
	shared := sources
	if len(sources) >= 2 {
		shared = slices.DeleteFunc(slices.Clone(sources), func(pillar string) bool {
			return pillar == "a11y" && !p.hasFrontendSourcesInWorkspaces(directory, p.options.Workspaces)
		})
	}
	add := func(child *Child) {
		if child != nil {
			children = append(children, *child)
		}
	}
	sharedRun := len(shared) >= 2
	if sharedRun {
		sourceCommands = p.sharedChildren(directory, shared, add)
	}
	for _, pillar := range selected {
		if sharedRun && slices.Contains(shared, pillar) {
			continue
		}
		switch {
		case pillar == "a11y" && !slices.Contains(shared, pillar):
			children = append(children, p.noFrontend(directory))
		case pillar == "a11y":
			// Alone among the source checkers, its child is the one Discover replays.
			if len(sources) == 1 {
				sourceCommands = []string{"a11y"}
			}
			if !p.hasFrontendSourcesInWorkspaces(directory, p.options.Workspaces) {
				children = append(children, p.noFrontend(directory))
				continue
			}
			add(&Child{Pillars: []string{"a11y"}, Argv: p.checkerArgv("a11y", directory, p.pillarFlags("a11y"))})
			if sourceCommands == nil {
				sourceCommands = []string{"a11y"}
			}
		case pillar == "perf":
			child := p.sourceChild(pillar, directory)
			if child != nil && sourceCommands == nil {
				sourceCommands = []string{pillar}
			}
			add(child)
		case pillar == "rel":
			child := p.sourceChild("rel", directory)
			if child != nil && sourceCommands == nil {
				sourceCommands = []string{"rel"}
			}
			add(child)
			add(p.contractsChild())
		case pillar == "maint":
			argv := append([]string{"maint", directoryArgument(p.checkRelative(directory))}, p.workspaceArguments()...)
			add(&Child{Pillars: []string{"maint"}, Argv: append(argv, p.pillarFlags("maint")...)})
		case pillar == "sec":
			flags := p.pillarFlags("sec")
			if p.hasSourceConfig(directory, flags) {
				extra := []string{}
				if p.options.Flags.Online {
					extra = append(extra, "--online")
				}
				add(&Child{Pillars: []string{"sec"}, Argv: p.checkerArgv("sec", directory, flags, extra...)})
				if sourceCommands == nil {
					sourceCommands = []string{"sec"}
				}
				continue
			}
			if child := p.fileSecurity(directory); child != nil {
				add(child)
				// `sec deps` reads lockfiles alone; `sec -p` also reports the infrastructure files.
				if sourceCommands == nil && child.Argv[1] == "-p" {
					sourceCommands = []string{"sec"}
				}
				continue
			}
			p.noteUnreadableFolders(directory)
			p.childNote("Note: no tsconfig.json or jsconfig.json in " + directory + p.missingSourcesDetail(directory) +
				"; skipped the security checker.")
		}
	}
	return children, sourceCommands
}

// sharedChildren is runSharedSourceCheck of pillars.ts.
func (p *planner) sharedChildren(directory string, shared []string, add func(*Child)) []string {
	primary := shared[0]
	for _, pillar := range shared {
		if pillar != "sec" {
			primary = pillar
			break
		}
	}
	others := slices.DeleteFunc(slices.Clone(shared), func(pillar string) bool { return pillar == primary })
	flags := p.pillarFlags(primary)
	if !p.hasSourceConfig(directory, flags) {
		return p.withoutSourceConfig(directory, shared, add)
	}
	sharedFlags := slices.Clone(flags)
	for _, other := range others {
		for _, ruleID := range p.options.Flags.Ignore[other] {
			sharedFlags = append(sharedFlags, optionArguments("--ignore", ruleID)...)
		}
	}
	extra := append([]string{"--with", strings.Join(others, ",")}, sharedFlags...)
	if slices.Contains(shared, "sec") && p.options.Flags.Online {
		extra = append(extra, "--online")
	}
	argv := append([]string{primary, "-p", directoryArgument(p.checkRelative(directory))}, p.workspaceArguments()...)
	add(&Child{Pillars: shared, Argv: append(argv, extra...)})
	// The finish of this shared child compares the contracts too and merges them into its reliability report, so the
	// contracts child is listed without a command to run.
	if slices.Contains(shared, "rel") && p.contractFlags() != nil {
		add(&Child{Pillars: []string{"rel"}})
	}
	return append([]string{primary}, others...)
}

// withoutSourceConfig is runWithoutSourceConfig of pillars.ts: only the parts that need no config still run.
func (p *planner) withoutSourceConfig(directory string, shared []string, add func(*Child)) []string {
	var fileSecurity *Child
	if slices.Contains(shared, "sec") {
		fileSecurity = p.fileSecurity(directory)
	}
	markupPerformance := slices.Contains(shared, "perf") && p.mayHavePerfMarkup(directory)
	needsConfig := []string{}
	for _, pillar := range shared {
		if pillar != "a11y" && !(pillar == "perf" && markupPerformance) {
			needsConfig = append(needsConfig, pillar)
		}
	}
	if len(needsConfig) > 0 {
		p.noteUnreadableFolders(directory)
		skipped := "the " + titleList(needsConfig) + " checkers"
		if len(needsConfig) == 1 {
			skipped = "the " + titleList(needsConfig) + " checker"
		}
		if fileSecurity != nil {
			skipped = "the source checks"
		}
		p.childNote("Note: no tsconfig.json or jsconfig.json in " + directory + p.missingSourcesDetail(directory) + "; skipped " + skipped + ".")
	}
	var sourceCommands []string
	for _, pillar := range shared {
		switch pillar {
		case "sec":
			add(fileSecurity)
			// Without markup for perf to check this `sec -p` is the only child that reads files, so it is replayed.
			if fileSecurity != nil && fileSecurity.Argv[1] == "-p" && !markupPerformance {
				sourceCommands = []string{"sec"}
			}
		case "rel":
			add(p.contractsChild())
		case "a11y":
			add(&Child{Pillars: []string{"a11y"}, Argv: p.checkerArgv("a11y", directory, p.pillarFlags("a11y"))})
			if sourceCommands == nil {
				sourceCommands = []string{"a11y"}
			}
		case "perf":
			if markupPerformance {
				add(p.sourceChild("perf", directory))
				sourceCommands = []string{"perf"}
			}
		}
	}
	return sourceCommands
}

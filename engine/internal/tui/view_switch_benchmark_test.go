package tui

import (
	"fmt"
	"strconv"
	"testing"
)

// Draw full frames without retaining the entire benchmark's terminal output.
type viewSwitchScreen struct{}

func (viewSwitchScreen) Size() (int, int)          { return 120, 30 }
func (viewSwitchScreen) Write(string, func()) bool { return true }
func (viewSwitchScreen) Restore()                  {}

func BenchmarkControllerViewSwitch(b *testing.B) {
	const findingsPerFile = 10
	const rulesPerProject = 50
	for _, count := range []int{100, 50_000} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			report := &Report{Findings: make([]*Finding, count), Selected: 1, Ran: 1}
			for index := range report.Findings {
				file := fmt.Sprintf("src/module-%05d.ts", index/findingsPerFile)
				report.Findings[index] = &Finding{
					ID: strconv.Itoa(index), RuleID: fmt.Sprintf("rule-%02d", index%rulesPerProject),
					Pillar: "performance", CheckerShort: "perf", Level: levelWarning,
					File: file, Location: file + ":" + strconv.Itoa(index%findingsPerFile+1),
					Message: "Repeated work in loop",
				}
			}
			browser := newController(session{screen: viewSwitchScreen{}}, report, 0)
			browser.keypress(keypress{text: "3"})
			browser.keypress(keypress{pressed: key{name: "end"}})
			tab := keypress{pressed: key{name: "tab"}}
			b.ReportAllocs()
			for b.Loop() {
				browser.keypress(tab) // Rule
				browser.keypress(tab) // File
				browser.keypress(tab) // Flat
			}
			if browser.state.mode != modeFlat || findingAt(browser.getRows(), browser.state.cursor) != report.Findings[count-1] {
				b.Fatal("lost the selection while cycling views")
			}
		})
	}
}

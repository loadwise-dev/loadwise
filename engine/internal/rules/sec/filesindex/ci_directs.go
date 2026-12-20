package filesindex

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// FileCheckReplay replays a `check(file, text)` file function with the golden's fileArgument and target text.
func FileCheckReplay(check func(file string, text string) []model.FileFinding) rule.DirectFunction {
	return func(call *rule.DirectCall) ([]*rule.Finding, error) {
		text, err := directTargetText(call)
		if err != nil {
			return nil, err
		}
		file, err := directFileArgument(call)
		if err != nil {
			return nil, err
		}
		return check(file, text), nil
	}
}

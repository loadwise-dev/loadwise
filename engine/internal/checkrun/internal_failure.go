package checkrun

import "fmt"

// internalFailure is a state no input can reach. It ends the check as an unexpected failure of pillar, never as a
// report that silently lacks something.
func internalFailure(pillar, format string, arguments ...any) error {
	return fmt.Errorf("The %s checker failed: "+format, append([]any{checkerNames[pillar]}, arguments...)...)
}

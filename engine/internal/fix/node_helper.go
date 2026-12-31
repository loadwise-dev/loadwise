package fix

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// errHelperStopped is a helper that can answer nothing more; any other error is an answer.
var errHelperStopped = errors.New("the Node.js helper stopped")

//go:embed node_helper.cjs
var nodeHelperProtocol string

// nodeHelper runs a script of ours in Node, for the two things a fix needs that are JavaScript: the project's Prettier
// and a user's recipe. It starts with the first request and answers one JSON line for each.
type nodeHelper struct {
	node, script string
	// name is what the script runs, for messages.
	name string
	// timeout ends the whole helper; zero means none.
	timeout time.Duration
	// stderr receives what the script and the code it runs print, nil to drop it.
	stderr  io.Writer
	stop    context.CancelFunc
	ctx     context.Context
	command *exec.Cmd
	input   io.WriteCloser
	output  *bufio.Reader
	failure error
}

func (helper *nodeHelper) start() error {
	if helper.command != nil {
		return nil
	}
	if helper.node == "" {
		return errors.New("Node.js was not found")
	}
	helper.ctx, helper.stop = context.WithCancel(context.Background())
	if helper.timeout > 0 {
		helper.ctx, helper.stop = context.WithTimeout(context.Background(), helper.timeout)
	}
	command := exec.CommandContext(helper.ctx, helper.node, "-e", nodeHelperProtocol+helper.script)
	system.HideWindow(command)
	system.ChildEnvironment(nil).Each(func(name, value string) { command.Env = append(command.Env, name+"="+value) })
	command.Stderr = helper.stderr
	var err error
	if helper.input, err = command.StdinPipe(); err != nil {
		return err
	}
	output, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	helper.output = bufio.NewReader(output)
	if err := command.Start(); err != nil {
		return err
	}
	helper.command = command
	return nil
}

func (helper *nodeHelper) stopped(err error) error {
	helper.failure = err
	if helper.ctx != nil && errors.Is(helper.ctx.Err(), context.DeadlineExceeded) {
		helper.failure = fmt.Errorf("%s did not finish in %d seconds", helper.name, int(helper.timeout.Seconds()))
	}
	return errHelperStopped
}

// ask sends one request. After errHelperStopped, failure says why.
func ask[Result any](helper *nodeHelper, request any) (result Result, err error) {
	if helper.failure != nil {
		return result, errHelperStopped
	}
	line, err := json.Marshal(request)
	if err != nil {
		return result, err
	}
	if err := helper.start(); err != nil {
		return result, helper.stopped(err)
	}
	ended := fmt.Errorf("%s stopped before it finished", helper.name)
	if _, err := helper.input.Write(append(line, '\n')); err != nil {
		return result, helper.stopped(ended)
	}
	reply, err := helper.output.ReadBytes('\n')
	if err != nil {
		return result, helper.stopped(ended)
	}
	var answer struct {
		Result Result  `json:"result"`
		Error  *string `json:"error"`
	}
	if err := json.Unmarshal(reply, &answer); err != nil {
		return result, helper.stopped(err)
	}
	if answer.Error != nil {
		return result, errors.New(*answer.Error)
	}
	return answer.Result, nil
}

// close ends the helper; it has nothing left to do.
func (helper *nodeHelper) close() {
	if helper.command != nil {
		_ = helper.input.Close()
		helper.stop()
		_ = helper.command.Wait()
	}
}

package fixwrite

import (
	"os"
	"os/signal"
	"sync"
	"syscall"
)

// Handles interrupts during a fix write. On Windows, Ctrl+C and Ctrl+Break arrive as SIGINT and a closed console as
// SIGTERM.
var heldSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

var (
	interrupts     = make(chan os.Signal, 1)
	interruptMutex sync.Mutex
	interruptHolds int
	// released is told when the last hold ends.
	released = sync.NewCond(&interruptMutex)
	// exitProcess ends the process after a held interrupt; tests replace it.
	exitProcess = os.Exit
)

const signalExitBase = 128

// HoldInterrupts lets the writes that follow finish before Ctrl+C or a stop request ends the process. By default it
// would end at once, which leaves some of the files changed and the staged copies beside them. The outermost release
// ends the process when an interrupt came meanwhile, so what a run records about its writes belongs before it.
func HoldInterrupts() (release func()) {
	interruptMutex.Lock()
	defer interruptMutex.Unlock()
	if interruptHolds == 0 {
		signal.Notify(interrupts, heldSignals...)
	}
	interruptHolds++
	return sync.OnceFunc(releaseInterrupts)
}

// Interrupted reports a signal that waits for the release. A run of several writes asks before each one, so it can stop
// there and still record the writes it made.
func Interrupted() bool {
	return len(interrupts) > 0
}

func releaseInterrupts() {
	interruptMutex.Lock()
	defer interruptMutex.Unlock()
	interruptHolds--
	if interruptHolds > 0 {
		return
	}
	released.Broadcast()
	// Stop waits for signals on their way to the channel, so none is lost between the two.
	signal.Stop(interrupts)
	select {
	case received := <-interrupts:
		code := signalExitBase
		if number, ok := received.(syscall.Signal); ok {
			code += int(number)
		}
		exitProcess(code)
	default:
	}
}

// WaitForBatches returns once no write is under way, with what its caller records about it. A process that ends on its
// own, such as a language server told to exit, calls it first. It does not keep new writes from starting.
func WaitForBatches() {
	interruptMutex.Lock()
	defer interruptMutex.Unlock()
	for interruptHolds > 0 {
		released.Wait()
	}
}

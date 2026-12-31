package replay

import (
	"fmt"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// inputs are what stands for one query that a replay cannot ask again.
type inputs struct {
	// queries are asked on a replay in its place.
	queries []observed.Query
	// paths are stamped like the paths the check read itself.
	paths map[string]observed.Kind
	// answer is what the engine's own version of the query answered (observed.Model), for a query that has one. Its
	// reads are in the check's record and stand for the query when Git answered the same.
	answer *[32]byte
	// outside: a search that fails because its folder is in no repository, and keeps failing until it is in one.
	outside bool
	err     error
}

// standsFor reports why the inputs cannot stand for the query as Git answered it, nil when they can.
func (stand *inputs) standsFor(query observed.Query) error {
	command := "git " + strings.Join(query.Args, " ")
	switch {
	case stand == nil:
		return fmt.Errorf("%s reads what a stored result cannot follow", command)
	case stand.err != nil:
		return stand.err
	case stand.answer != nil && *stand.answer != query.Answer:
		return fmt.Errorf("%s answered what the engine's own listing does not", command)
	case stand.answer == nil && !stand.outside && query.Status != 0 && query.Status != 1:
		return fmt.Errorf("%s failed with status %d", command, query.Status)
	}
	return nil
}

// followed holds the inputs of the queries of one check. They are worked out beside the query itself, from the
// moment it is asked: each takes a few runs of git, which would otherwise delay the end of every check that is
// stored, and what Git reads is asked about as close as possible to the moment Git reads it.
type followed struct {
	working sync.WaitGroup
	mutex   sync.Mutex
	closed  bool
	inputs  map[string]*inputs
}

// identityOf tells the questions of a check apart.
func identityOf(query observed.Query) string {
	return strings.Join(append([]string{query.Runner, query.Directory, query.Options}, query.Args...), "\x00")
}

// follow starts on the inputs of a question that is about to be asked, once per question.
func (queries *followed) follow(query observed.Query) {
	if repeatableGit(query.Args) {
		return
	}
	identity := identityOf(query)
	result := &inputs{}
	queries.mutex.Lock()
	if queries.closed {
		queries.mutex.Unlock()
		return
	}
	_, known := queries.inputs[identity]
	if !known {
		if queries.inputs == nil {
			queries.inputs = map[string]*inputs{}
		}
		queries.inputs[identity] = result
	}
	if !known {
		queries.working.Go(func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					result.err = fmt.Errorf("the inputs of git %s could not be worked out: %v", strings.Join(query.Args, " "), recovered)
				}
			}()
			if treeSearch(query.Args) {
				result.paths = map[string]observed.Kind{}
				searchInputs(query, result)
				return
			}
			answer, known := observed.Modelled(query.Directory, query.Args)
			switch {
			case !known:
				result.err = fmt.Errorf("git %s reads what a stored result cannot follow", strings.Join(query.Args, " "))
			case answer.Failure != "":
				result.err = fmt.Errorf("the engine's own listing failed: %s", answer.Failure)
			default:
				digest := answer.Digest()
				result.answer = &digest
			}
		})
	}
	queries.mutex.Unlock()
}

// finished stops accepting new queries and waits for the inputs of every query recorded so far.
func (queries *followed) finished() map[string]*inputs {
	queries.mutex.Lock()
	queries.closed = true
	queries.mutex.Unlock()
	queries.working.Wait()
	queries.mutex.Lock()
	defer queries.mutex.Unlock()
	return queries.inputs
}

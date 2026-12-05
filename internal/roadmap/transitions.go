package roadmap

import (
	"errors"
	"fmt"
)

// ErrTransition is returned for a transition the state machine does not allow.
var ErrTransition = errors.New("transition not allowed")

// ErrPrerequisites is returned when a step's in-path prerequisites are not done yet.
var ErrPrerequisites = errors.New("prerequisites not completed")

var transitions = map[Status][]Status{
	NotStarted: {InProgress, Completed, Blocked, Skipped},
	InProgress: {Completed, Blocked, Skipped, NotStarted},
	Blocked:    {InProgress, NotStarted, Skipped},
	Skipped:    {NotStarted, InProgress},
	Completed:  {InProgress}, // reopen
}

// Allowed returns the statuses reachable from s, in display order.
func Allowed(s Status) []Status { return transitions[s] }

// CheckTransition validates moving a step from one status to another.
// prereqsDone reports whether every in-path prerequisite is completed or skipped.
func CheckTransition(from, to Status, prereqsDone bool) error {
	if !to.Valid() {
		return fmt.Errorf("%w: unknown status %q", ErrTransition, to)
	}
	allowed := false
	for _, s := range transitions[from] {
		allowed = allowed || s == to
	}
	if !allowed {
		return fmt.Errorf("%w: %s → %s", ErrTransition, from.Label(), to.Label())
	}
	if (to == InProgress || to == Completed) && !prereqsDone {
		return ErrPrerequisites
	}
	return nil
}

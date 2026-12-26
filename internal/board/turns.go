package board

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// newTitles is the turn for making a label or a project. No task has this id.
const newTitles = 0

// Turns lets the calls of one server take turns where a write depends on what was read before it, or
// where two writes belong together. Vikunja has no write that fails when somebody else was faster.
//
// A call can wait for newTitles while it has the turn of a task. The other way round, two calls could
// wait for each other for ever.
type Turns struct {
	lock   sync.Mutex
	byTask map[int64]*turn // Those that a call has or waits for.
	ended  atomic.Uint64   // How many turns have ended, of any task.
}

type turn struct {
	taken chan struct{}
	users int
}

// NewTurns returns the turns of a server.
func NewTurns() *Turns { return &Turns{byTask: map[int64]*turn{}} }

func (t *Turns) enter(taskID int64) *turn {
	t.lock.Lock()
	defer t.lock.Unlock()
	one := t.byTask[taskID]
	if one == nil {
		one = &turn{taken: make(chan struct{}, 1)}
		t.byTask[taskID] = one
	}
	one.users++
	return one
}

func (t *Turns) leave(taskID int64) {
	t.lock.Lock()
	defer t.lock.Unlock()
	one := t.byTask[taskID]
	if one.users--; one.users == 0 {
		delete(t.byTask, taskID)
	}
}

// TaskInTurn reads a task when no other call of this server changes it. A write decides from this task
// and not from one that an earlier turn may have changed since. The caller ends the turn with done.
func (s *Session) TaskInTurn(ctx context.Context, ref args.Ref) (task vikunja.Task, done func(), err error) {
	id, stated := ref.ID()
	ended := s.Turns.ended.Load() // Before the task is read.
	if !stated {
		if task, err = s.Task(ctx, ref); err != nil {
			return task, nil, err
		}
		id = task.ID
	}
	if done, err = s.Turn(ctx, id); err != nil {
		return task, nil, err
	}
	// Every earlier turn of this task is counted by now. If the count is the same, they all ended before
	// the task was read, so it shows what they wrote.
	if !stated && s.Turns.ended.Load() == ended {
		return task, done, nil
	}
	if task, err = s.TaskByID(ctx, id); err != nil {
		done()
		return task, nil, err
	}
	return task, done, nil
}

// Turn waits until no other call of this server has the turn. The caller ends it with done.
func (s *Session) Turn(ctx context.Context, taskID int64) (done func(), err error) {
	one := s.Turns.enter(taskID)
	select {
	case one.taken <- struct{}{}:
		return func() {
			s.Turns.ended.Add(1) // Before the next call can have the turn: TaskInTurn relies on it.
			<-one.taken
			s.Turns.leave(taskID)
		}, nil
	case <-ctx.Done():
		s.Turns.leave(taskID)
		what := "the same task"
		if taskID == newTitles {
			what = "a new label or project"
		}
		return nil, Fail(string(vikunja.Timeout), "other calls to this server took too long with %s. This step wrote nothing", what)
	}
}

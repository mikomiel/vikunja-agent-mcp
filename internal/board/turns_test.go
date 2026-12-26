package board

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
)

func TestTurns(t *testing.T) {
	s := &Session{Turns: NewTurns()}
	done, err := s.Turn(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{0, 8, 7 + 64} {
		if other, err := s.Turn(t.Context(), id); err != nil {
			t.Errorf("task %d waits for another one: %v", id, err)
		} else {
			other()
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	_, err = s.Turn(ctx, 7)
	if failed, ok := errors.AsType[*Error](err); !ok || failed.Code() != "timeout" {
		t.Errorf("got %v, want a timeout", err)
	}
	done()
	if done, err = s.Turn(t.Context(), 7); err != nil {
		t.Fatal(err)
	}
	done()
	if len(s.Turns.byTask) != 0 {
		t.Errorf("%d turns are left", len(s.Turns.byTask))
	}
}

// demoTask is a Vikunja with the task DEMO-1, whose id is 7 and whose title changes. The function gives
// each call a session of its own, and reading runs between the read of DEMO-1 and its answer.
func demoTask(t *testing.T, title *atomic.Int64, reading func()) (call func() *Session, turns *Turns, paths *[]string) {
	t.Helper()
	first, paths := found(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/projects" {
			fmt.Fprint(w, `{"items":[{"id":3,"title":"Demo","identifier":"DEMO"}],"page":1,"per_page":50,"total":1,"total_pages":1}`)
			return
		}
		answer := fmt.Sprintf(`{"id":7,"project_id":3,"title":"%d"}`, title.Load())
		if strings.HasSuffix(r.URL.Path, "/by-index/1") {
			reading()
		}
		fmt.Fprint(w, answer)
	})
	turns = NewTurns()
	return func() *Session { return &Session{Call: first.Call, Turns: turns} }, turns, paths
}

func TestATaskIsReadAgainOnlyAfterAnotherTurn(t *testing.T) {
	var title atomic.Int64
	var reading func()
	call, turns, paths := demoTask(t, &title, func() { reading() })
	other := func() func() {
		done, err := call().Turn(t.Context(), 7)
		if err != nil {
			t.Fatal(err)
		}
		return func() { title.Add(1); done() }
	}
	const list, byIndex, byID = "/projects", "/projects/3/tasks/by-index/1", "/tasks/7"
	for _, one := range []struct {
		name  string
		ref   args.Ref
		setUp func() // Sets what happens during the read.
		want  []string
	}{
		{"no other call", "DEMO-1", func() {}, []string{list, byIndex}},
		{"an id", "7", func() {}, []string{byID}},
		{"a turn that ended before", "DEMO-1", func() { other()() }, []string{list, byIndex}},
		{"a turn within the read", "DEMO-1", func() { reading = func() { other()() } }, []string{list, byIndex, byID}},
		{"a turn that ends within the read", "DEMO-1", func() { reading = other() }, []string{list, byIndex, byID}},
		{"a turn that ends after the read", "DEMO-1", func() {
			end := other()
			reading = func() {
				go func() {
					for waiting := false; !waiting; time.Sleep(time.Millisecond) {
						turns.lock.Lock()
						waiting = turns.byTask[7].users == 2
						turns.lock.Unlock()
					}
					end()
				}()
			}
		}, []string{list, byIndex, byID}},
	} {
		reading = func() {}
		one.setUp()
		*paths = nil
		task, done, err := call().TaskInTurn(t.Context(), one.ref)
		if err != nil {
			t.Fatalf("%s: %v", one.name, err)
		}
		if want := fmt.Sprint(title.Load()); task.Title != want {
			t.Errorf("%s: got the task as it was at %s, want %s", one.name, task.Title, want)
		}
		done()
		if !slices.Equal(*paths, one.want) {
			t.Errorf("%s: requests %q, want %q", one.name, *paths, one.want)
		}
	}
}

// Each call writes what it read plus one, so an update that is lost is missing in the sum.
func TestCallsAtTheSameTimeLoseNoUpdate(t *testing.T) {
	var title atomic.Int64
	call, _, _ := demoTask(t, &title, func() {})
	const callers, times = 8, 25
	var all sync.WaitGroup
	for range callers {
		all.Go(func() {
			for range times {
				task, done, err := call().TaskInTurn(t.Context(), "DEMO-1")
				if err != nil {
					t.Error(err)
					return
				}
				read, _ := strconv.ParseInt(task.Title, 10, 64)
				title.Store(read + 1)
				done()
			}
		})
	}
	all.Wait()
	if got := title.Load(); got != callers*times {
		t.Errorf("%d of %d updates are left", got, callers*times)
	}
}

// A call that gets the turn must find the one before it counted. Here that turn cannot be given up yet.
func TestATurnIsCountedBeforeItIsFree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Session{Turns: NewTurns()}
		done, err := s.Turn(t.Context(), 7)
		if err != nil {
			t.Fatal(err)
		}
		taken := s.Turns.byTask[7].taken
		<-taken
		go done()
		synctest.Wait()
		if got := s.Turns.ended.Load(); got != 1 {
			t.Errorf("%d turns are counted, want 1", got)
		}
		taken <- struct{}{}
	})
}

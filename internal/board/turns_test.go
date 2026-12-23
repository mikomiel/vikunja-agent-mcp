package board

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTurns(t *testing.T) {
	s := &Session{Turns: NewTurns()}
	done, err := s.Turn(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	for _, id := range []int64{0, 8, 7 + 64} {
		if other, err := s.Turn(ctx, id); err != nil {
			t.Errorf("task %d waits for another one: %v", id, err)
		} else {
			other()
		}
	}
	_, err = s.Turn(ctx, 7)
	if failed, ok := errors.AsType[*Error](err); !ok || failed.Code() != "timeout" {
		t.Errorf("got %v, want a timeout", err)
	}
	done()
	done()
	if done, err = s.Turn(t.Context(), 7); err != nil {
		t.Fatal(err)
	}
	done()
	if len(s.Turns.byTask) != 0 {
		t.Errorf("%d turns are left", len(s.Turns.byTask))
	}
}

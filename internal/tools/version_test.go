package tools_test

import (
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The version is compared in the turn of the task, so two edits of the same read cannot both pass.
func TestOneOfTwoEditsOfOneVersionIsRefused(t *testing.T) {
	var version, refused atomic.Int32
	session := connected(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PATCH" {
			time.Sleep(20 * time.Millisecond)
			version.Add(1)
		}
		fmt.Fprintf(w, `{"id":7,"identifier":"DEMO-1","updated":"v%d"}`, version.Load())
	})
	var calls sync.WaitGroup
	for range 2 {
		calls.Go(func() {
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "vikunja_update_task", Arguments: map[string]any{
				"task_id": 7, "description": "The new plan", "if_unchanged_since": "v0",
			}})
			if err != nil {
				t.Error(err)
			} else if result.IsError {
				refused.Add(1)
			}
		})
	}
	calls.Wait()
	if refused.Load() != 1 || version.Load() != 1 {
		t.Errorf("%d calls were refused and %d writes were made", refused.Load(), version.Load())
	}
}

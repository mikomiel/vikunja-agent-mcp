package tools

import (
	json "encoding/json/v2"
	"reflect"
	"testing"
	"time"
)

func TestTaskPayload(t *testing.T) {
	table := payloads(t)
	ran := 0
	for _, group := range table {
		if group.Op != "task_payload" {
			continue
		}
		for _, one := range group.Cases {
			t.Run(one.Name, func(t *testing.T) {
				if one.In["done"] != nil || one.In["end_date"] != nil { // Other tools close a task; none sets an end.
					t.Skip("no argument of update_task")
				}
				var zone string
				var now time.Time
				var severities map[string]int
				for name, out := range map[string]any{"tz": &zone, "now": &now, "severities": &severities} {
					if err := json.Unmarshal(one.In[name], out); err != nil {
						t.Fatal(err)
					}
					delete(one.In, name)
				}
				location, err := time.LoadLocation(zone)
				if err != nil {
					t.Fatal(err)
				}
				passed, err := json.Marshal(one.In)
				if err != nil {
					t.Fatal(err)
				}
				var in updateTaskArgs
				if err := json.Unmarshal(passed, &in, json.RejectUnknownMembers(true)); err != nil {
					t.Fatal(err)
				}
				body, err := in.body(clock{now, location}, severities)
				if one.Error {
					if err == nil {
						t.Errorf("accepted: %+v", body)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				content, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				var got map[string]any
				if err := json.Unmarshal(content, &got); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, one.Out) {
					t.Errorf("got %v, want %v", got, one.Out)
				}
			})
			ran++
		}
	}
	if ran == 0 {
		t.Error("the table has no payloads")
	}
}

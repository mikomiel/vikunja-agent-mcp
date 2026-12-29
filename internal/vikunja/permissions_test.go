package vikunja

import (
	json "encoding/json/v2"
	"maps"
	"os"
	"slices"
	"testing"
)

func cloneSortedSet(in map[string][]string) map[string][]string {
	out := make(map[string][]string, len(in))
	for group, names := range in {
		sorted := slices.Clone(names)
		slices.Sort(sorted)
		out[group] = sorted
	}
	return out
}

func TestPermissionSetsMatchContract(t *testing.T) {
	content, err := os.ReadFile("../../tests/contract/permissions.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Workflow map[string][]string `json:"workflow"`
		ReadOnly map[string][]string `json:"read_only"`
		Admin    map[string][]string `json:"admin"`
	}
	if err := json.Unmarshal(content, &contract, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		got  map[string][]string
		want map[string][]string
	}{
		{"workflow", workflowPermissions, contract.Workflow},
		{"read_only", readOnlyPermissions, contract.ReadOnly},
		{"admin", adminPermissions, contract.Admin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := cloneSortedSet(tc.got)
			want := cloneSortedSet(tc.want)
			if !maps.EqualFunc(got, want, slices.Equal) {
				t.Errorf("permission set %s drifted from tests/contract/permissions.json:\ngot:  %v\nwant: %v", tc.name, got, want)
			}
		})
	}
}

func mergePermissionMaps(parts ...map[string][]string) map[string][]string {
	out := map[string][]string{}
	for _, part := range parts {
		for group, names := range part {
			out[group] = append(out[group], names...)
		}
	}
	return out
}

func TestDiffPermissions(t *testing.T) {
	t.Run("standard_exact", func(t *testing.T) {
		missing, unnecessary, optional := DiffPermissions(workflowPermissions, false, false)
		if len(missing) != 0 || len(unnecessary) != 0 || len(optional) != 0 {
			t.Errorf("got missing=%v unnecessary=%v optional=%v, want all empty", missing, unnecessary, optional)
		}
	})

	t.Run("standard_optional_projects_create", func(t *testing.T) {
		held := mergePermissionMaps(workflowPermissions, map[string][]string{"projects": {"create"}})
		missing, unnecessary, optional := DiffPermissions(held, false, false)
		if len(missing) != 0 || len(unnecessary) != 0 || !slices.Equal(optional, []string{"projects.create"}) {
			t.Errorf("got missing=%v unnecessary=%v optional=%v", missing, unnecessary, optional)
		}
	})

	t.Run("read_only_flags_projects_create_and_writes", func(t *testing.T) {
		held := mergePermissionMaps(readOnlyPermissions, map[string][]string{
			"projects": {"create"},
			"tasks":    {"create"},
		})
		missing, unnecessary, optional := DiffPermissions(held, true, false)
		wantUnnecessary := []string{"projects.create", "tasks.create"}
		if len(missing) != 0 || !slices.Equal(unnecessary, wantUnnecessary) || len(optional) != 0 {
			t.Errorf("got missing=%v unnecessary=%v optional=%v, want unnecessary=%v", missing, unnecessary, optional, wantUnnecessary)
		}
	})

	t.Run("admin_requires_workflow_and_admin", func(t *testing.T) {
		missing, unnecessary, optional := DiffPermissions(workflowPermissions, false, true)
		wantMissing := []string{
			"projects.create",
			"projects_teams.create",
			"projects_users.create",
			"teams.create",
			"teams.read_all",
			"teams_members.create",
			"teams_members.delete",
		}
		if !slices.Equal(missing, wantMissing) || len(unnecessary) != 0 || len(optional) != 0 {
			t.Errorf("got missing=%v unnecessary=%v optional=%v, want missing=%v", missing, unnecessary, optional, wantMissing)
		}
	})

	t.Run("admin_exact", func(t *testing.T) {
		held := mergePermissionMaps(workflowPermissions, adminPermissions)
		missing, unnecessary, optional := DiffPermissions(held, false, true)
		if len(missing) != 0 || len(unnecessary) != 0 || len(optional) != 0 {
			t.Errorf("got missing=%v unnecessary=%v optional=%v, want all empty", missing, unnecessary, optional)
		}
	})

	t.Run("nil_held_returns_all_missing_and_non_nil_slices", func(t *testing.T) {
		missing, unnecessary, optional := DiffPermissions(nil, true, false)
		if len(missing) == 0 || unnecessary == nil || optional == nil || len(unnecessary) != 0 || len(optional) != 0 {
			t.Errorf("got missing=%v unnecessary=%#v optional=%#v", missing, unnecessary, optional)
		}
	})

	t.Run("missing_and_unnecessary_sorted_and_deduped", func(t *testing.T) {
		held := map[string][]string{
			"other":  {"user", "user", "tokens"},
			"labels": {"read_all"},
		}
		missing, unnecessary, optional := DiffPermissions(held, true, false)
		if !slices.IsSorted(missing) || !slices.Equal(unnecessary, []string{"other.tokens"}) || len(optional) != 0 {
			t.Errorf("got missing=%v unnecessary=%v optional=%v", missing, unnecessary, optional)
		}
		if slices.Contains(missing, "other.user") || slices.Contains(missing, "labels.read_all") {
			t.Errorf("held permissions reported missing: %v", missing)
		}
	})
}

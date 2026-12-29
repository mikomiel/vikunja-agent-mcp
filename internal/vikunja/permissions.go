package vikunja

import "slices"

// Canonical permission sets matching tests/contract/permissions.json.
// Keep them in sync; TestPermissionSetsMatchContract enforces exact equality.
var (
	workflowPermissions = map[string][]string{
		"labels":          {"create", "delete", "read_all"},
		"other":           {"user"},
		"projects":        {"read_all", "read_one", "tasks_by_index", "users_search", "views_buckets_tasks", "views_buckets_tasks_update"},
		"projects_views":  {"read_all"},
		"tasks":           {"create", "delete", "read_all", "read_one", "update"},
		"tasks_assignees": {"create", "delete", "update_bulk"},
		"tasks_comments":  {"create", "read_all"},
		"tasks_labels":    {"create", "delete"},
		"tasks_relations": {"create", "delete"},
	}

	readOnlyPermissions = map[string][]string{
		"labels":         {"read_all"},
		"other":          {"user"},
		"projects":       {"read_all", "read_one", "tasks_by_index", "views_buckets_tasks"},
		"projects_views": {"read_all"},
		"tasks":          {"read_all", "read_one"},
		"tasks_comments": {"read_all"},
	}

	adminPermissions = map[string][]string{
		"projects":       {"create"},
		"projects_teams": {"create"},
		"projects_users": {"create"},
		"teams":          {"create", "read_all"},
		"teams_members":  {"create", "delete"},
	}

	optionalStandardPermissions = []string{"projects.create"}
)

func addPermissionSet(dst map[string]bool, perms map[string][]string) {
	for group, names := range perms {
		for _, name := range names {
			dst[group+"."+name] = true
		}
	}
}

// DiffPermissions compares the permissions reported by GET /api/v2/token/test against the
// canonical permission set for the active mode. Returned slices are sorted "group.name" entries
// and never nil.
//
// In standard mode (!readOnly && !admin), "projects.create" is treated as optional: it is never
// flagged as missing, and when held it is returned in optional rather than unnecessary.
func DiffPermissions(held map[string][]string, readOnly, admin bool) (missing, unnecessary, optional []string) {
	expected := map[string]bool{}
	optionalSet := map[string]bool{}
	switch {
	case readOnly:
		addPermissionSet(expected, readOnlyPermissions)
	case admin:
		addPermissionSet(expected, workflowPermissions)
		addPermissionSet(expected, adminPermissions)
	default:
		addPermissionSet(expected, workflowPermissions)
		for _, perm := range optionalStandardPermissions {
			optionalSet[perm] = true
		}
	}

	heldSet := map[string]bool{}
	addPermissionSet(heldSet, held)

	missing = []string{}
	for perm := range expected {
		if !heldSet[perm] {
			missing = append(missing, perm)
		}
	}
	slices.Sort(missing)

	unnecessary = []string{}
	optional = []string{}
	for perm := range heldSet {
		switch {
		case expected[perm]:
		case optionalSet[perm]:
			optional = append(optional, perm)
		default:
			unnecessary = append(unnecessary, perm)
		}
	}
	slices.Sort(unnecessary)
	slices.Sort(optional)
	return missing, unnecessary, optional
}

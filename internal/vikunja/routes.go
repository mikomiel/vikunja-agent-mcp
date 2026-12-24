package vikunja

import (
	"fmt"
	"net/url"
)

// Route is one operation of the API. It carries the permission that an API token needs for it, so
// that no request can be made whose permission this package does not know.
type Route struct {
	Method     string
	Path       string
	Permission string
}

var (
	ReadUser       = Route{"GET", "/user", "other.user"}
	ListProjects   = Route{"GET", "/projects", "projects.read_all"}
	CreateProject  = Route{"POST", "/projects", "projects.create"}
	ReadProject    = Route{"GET", "/projects/%v", "projects.read_one"}
	SearchUsers    = Route{"GET", "/projects/%v/users/search", "projects.users_search"}
	ListViews      = Route{"GET", "/projects/%v/views", "projects_views.read_all"}
	ListBuckets    = Route{"GET", "/projects/%v/views/%v/buckets/tasks", "projects.views_buckets_tasks"}
	MoveTask       = Route{"PUT", "/projects/%v/views/%v/buckets/%v/tasks", "projects.views_buckets_tasks_update"}
	ListTasks      = Route{"GET", "/tasks", "tasks.read_all"}
	ListTasksIn    = Route{"GET", "/projects/%v/tasks", "tasks.read_all"}
	CreateTask     = Route{"POST", "/projects/%v/tasks", "tasks.create"}
	ReadTask       = Route{"GET", "/tasks/%v", "tasks.read_one"}
	ReadTaskIndex  = Route{"GET", "/projects/%v/tasks/by-index/%v", "projects.tasks_by_index"}
	PatchTask      = Route{"PATCH", "/tasks/%v", "tasks.update"}
	ListLabels     = Route{"GET", "/labels", "labels.read_all"}
	CreateLabel    = Route{"POST", "/labels", "labels.create"}
	AttachLabel    = Route{"POST", "/tasks/%v/labels", "tasks_labels.create"}
	DetachLabel    = Route{"DELETE", "/tasks/%v/labels/%v", "tasks_labels.delete"}
	DeleteTask     = Route{"DELETE", "/tasks/%v", "tasks.delete"}
	DeleteLabel    = Route{"DELETE", "/labels/%v", "labels.delete"}
	CreateComment  = Route{"POST", "/tasks/%v/comments", "tasks_comments.create"}
	ListComments   = Route{"GET", "/tasks/%v/comments", "tasks_comments.read_all"}
	CreateRelation = Route{"POST", "/tasks/%v/relations", "tasks_relations.create"}
	DeleteRelation = Route{"DELETE", "/tasks/%v/relations/%v/%v", "tasks_relations.delete"}
	AddAssignee    = Route{"POST", "/tasks/%v/assignees", "tasks_assignees.create"}
	RemoveAssignee = Route{"DELETE", "/tasks/%v/assignees/%v", "tasks_assignees.delete"}
	SetAssignees   = Route{"PUT", "/tasks/%v/assignees/bulk", "tasks_assignees.update_bulk"}

	ShareWithUser = Route{"POST", "/projects/%v/users", "projects_users.create"}
	ShareWithTeam = Route{"POST", "/projects/%v/teams", "projects_teams.create"}
	ListTeams     = Route{"GET", "/teams", "teams.read_all"}
	CreateTeam    = Route{"POST", "/teams", "teams.create"}
	AddMember     = Route{"POST", "/teams/%v/members", "teams_members.create"}
	RemoveMember  = Route{"DELETE", "/teams/%v/members/%v", "teams_members.delete"}

	// testToken answers any valid token, whatever its permissions are.
	testToken = Route{"GET", "/token/test", ""}
)

// Routes returns every route that needs a permission.
func Routes() []Route {
	return []Route{
		ReadUser, ListProjects, CreateProject, ReadProject, SearchUsers,
		ListViews, ListBuckets, MoveTask, ListTasks, ListTasksIn,
		CreateTask, ReadTask, ReadTaskIndex, PatchTask, ListLabels,
		CreateLabel, AttachLabel, DetachLabel, ListComments, CreateRelation,
		AddAssignee, SetAssignees, RemoveAssignee, DeleteTask, CreateComment,
		DeleteLabel, DeleteRelation,
		ShareWithUser, ShareWithTeam, ListTeams, CreateTeam, AddMember, RemoveMember,
	}
}

// With returns the route with the ids in its path filled in.
func (r Route) With(ids ...int64) Route {
	filled := make([]any, len(ids))
	for i, id := range ids {
		filled[i] = id
	}
	r.Path = fmt.Sprintf(r.Path, filled...)
	return r
}

// ForRelation fills in DeleteRelation, whose path names the kind of the relation between two tasks.
func (r Route) ForRelation(taskID int64, kind string, otherID int64) Route {
	r.Path = fmt.Sprintf(r.Path, taskID, url.PathEscape(kind), otherID)
	return r
}

// ForMember fills in RemoveMember, whose path names the person.
func (r Route) ForMember(teamID int64, username string) Route {
	r.Path = fmt.Sprintf(r.Path, teamID, url.PathEscape(username))
	return r
}

func (r Route) String() string { return r.Method + " " + r.Path }

// permissions lists what a token needs for this request. Some values of `expand` need more.
func (r Route) permissions(query url.Values) []string {
	needed := []string{r.Permission}
	for _, one := range query["expand"] {
		if one == "comments" || one == "comment_count" {
			needed = append(needed, ListComments.Permission)
		}
	}
	return needed
}

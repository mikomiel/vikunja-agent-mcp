package vikunja

import "encoding/json/jsontext"

// NoDate is how Vikunja states that a date is not set.
const NoDate = "0001-01-01T00:00:00Z"

type User struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	// BotOwnerID is the person that a bot belongs to, and 0 for a person.
	BotOwnerID int64 `json:"bot_owner_id"`
}

type Project struct {
	ID              int64  `json:"id"`
	Title           string `json:"title"`
	Identifier      string `json:"identifier"`
	Description     string `json:"description"`
	Owner           *User  `json:"owner"`
	ParentProjectID int64  `json:"parent_project_id"`
	IsArchived      bool   `json:"is_archived"`
	IsFavorite      bool   `json:"is_favorite"`
}

type Team struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Members []User `json:"members"`
}

type View struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	ViewKind string `json:"view_kind"`
	// DoneBucketID is the lane that closes the tasks in it, and 0 when there is none.
	DoneBucketID int64 `json:"done_bucket_id"`
	// DefaultBucketID is the lane of a new task, and 0 for the first one.
	DefaultBucketID int64 `json:"default_bucket_id"`
	// BucketMode is "manual", or "filter" when a filter for each lane decides what is in it.
	BucketMode string `json:"bucket_configuration_mode"`
}

type Bucket struct {
	ID            int64   `json:"id"`
	Title         string  `json:"title"`
	ProjectViewID int64   `json:"project_view_id"`
	Count         int     `json:"count"` // Of all tasks in it.
	Position      float64 `json:"position"`
}

type Label struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

type Attachment struct {
	ID int64 `json:"id"`
}

type Task struct {
	ID                     int64             `json:"id"`
	Index                  int64             `json:"index"`
	Identifier             string            `json:"identifier"`
	Title                  string            `json:"title"`
	Description            string            `json:"description"`
	Done                   bool              `json:"done"`
	ProjectID              int64             `json:"project_id"`
	Priority               int               `json:"priority"`
	PercentDone            float64           `json:"percent_done"`
	RepeatAfter            int64             `json:"repeat_after"`
	RepeatMode             int               `json:"repeat_mode"`
	DueDate                string            `json:"due_date"`
	StartDate              string            `json:"start_date"`
	EndDate                string            `json:"end_date"`
	DoneAt                 string            `json:"done_at"`
	HexColor               string            `json:"hex_color"`
	CoverImageAttachmentID int64             `json:"cover_image_attachment_id"`
	Created                string            `json:"created"`
	Updated                string            `json:"updated"`
	Labels                 []Label           `json:"labels"`
	Assignees              []User            `json:"assignees"`
	Reminders              []jsontext.Value  `json:"reminders"`
	Attachments            []Attachment      `json:"attachments"`
	Related                map[string][]Task `json:"related_tasks"`
	// Buckets is only there when the read asked for `expand=buckets`.
	Buckets []Bucket `json:"buckets"`
	// Comments has the oldest comments at most, and only for `expand=comments`.
	Comments []Comment `json:"comments"`
	// CommentCount is only there for `expand=comment_count`.
	CommentCount *int `json:"comment_count"`
}

type Comment struct {
	ID      int64  `json:"id"`
	Comment string `json:"comment"`
	Author  *User  `json:"author"`
	Created string `json:"created"`
	Updated string `json:"updated"`
}

func (u User) RowID() int64       { return u.ID }
func (p Project) RowID() int64    { return p.ID }
func (v View) RowID() int64       { return v.ID }
func (l Label) RowID() int64      { return l.ID }
func (t Task) RowID() int64       { return t.ID }
func (t Team) RowID() int64       { return t.ID }
func (a Attachment) RowID() int64 { return a.ID }
func (c Comment) RowID() int64    { return c.ID }

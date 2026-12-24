package board

import "fmt"

// The codes of a failure that this server finds itself. One from Vikunja has a code of its own.
const (
	NotFound      = "not_found"
	Ambiguous     = "ambiguous"
	OutOfScope    = "out_of_scope" // Outside of the pinned project.
	Refused       = "refused"      // Against a rule of the board.
	Conflict      = "conflict"     // Somebody else changed it first.
	Misconfigured = "configuration"
)

// Error is a failure with a code that a program can decide on.
type Error struct{ code, text string }

func (e *Error) Error() string { return e.text }
func (e *Error) Code() string  { return e.code }

// Fail returns an Error with a formatted text.
func Fail(code, format string, args ...any) error {
	return &Error{code, fmt.Sprintf(format, args...)}
}

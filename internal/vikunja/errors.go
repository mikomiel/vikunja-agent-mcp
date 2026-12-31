package vikunja

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"
)

const maxErrorText = 400

// Kind is the way in which a request failed.
type Kind string

const (
	NoToken    Kind = "token"
	Refused    Kind = "http"
	Network    Kind = "network"
	Timeout    Kind = "timeout"
	Redirect   Kind = "redirect"
	TooLarge   Kind = "too_large"
	Unreadable Kind = "decode"
	Incomplete Kind = "incomplete"
)

// Why a token was refused: the Reason of a 401.
const (
	TokenInvalid      = "token_invalid"
	PermissionMissing = "permission_missing"
	ReasonUnknown     = "unknown"
)

// Error is one failed request. Decide on Kind, Status and Number, never on the message.
type Error struct {
	Kind   Kind
	Status int    // The HTTP status, for Refused and Redirect.
	Number int    // Vikunja's own number for the error, or 0.
	Reason string // For a 401: why the token was refused.
	Route  Route  // The API route that failed, when a request was sent.
	// Location is where a Redirect points to. No request follows it.
	Location string
	Message  string
	Foreign  bool          // A 401 or 403 that nothing shows to be of Vikunja.
	pause    time.Duration // How long a 429 asks to wait, or 0.
}

func (e *Error) Error() string { return e.Message }

// Code names the failure for a program that reads it: http_404, timeout, and so on.
func (e *Error) Code() string {
	if e.Kind == Refused {
		return fmt.Sprintf("%s_%d", e.Kind, e.Status)
	}
	return string(e.Kind)
}

// transient reports whether the same read may succeed a moment later.
func (e *Error) transient() bool {
	return e.Kind == Network || e.Kind == Timeout || slices.Contains([]int{429, 502, 503, 504}, e.Status)
}

// Unsure reports whether Vikunja may have done what the failed request asked for. A proxy gives up on
// requests that Vikunja still completes, so an answer of 500 or above says as little as none.
func (e *Error) Unsure() bool {
	return e.Status >= 500 || slices.Contains([]Kind{Network, Timeout, TooLarge, Unreadable}, e.Kind)
}

// problem returns the error code and a short text from the body of a refusal. own says that the body
// has the form of a Vikunja error: a code, as for every refused token, or the title and the status of
// an error without one.
func problem(content []byte) (number int, text string, own bool) {
	var said struct {
		Title   string `json:"title"`
		Detail  string `json:"detail"`
		Message string `json:"message"` // Instead of the two above when a token is refused.
		Code    int    `json:"code"`
		// Any kind of value: other programs put a word here.
		Status jsontext.Value `json:"status"`
		Errors []struct {
			Location string `json:"location"`
			Message  string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(content, &said, jsontext.AllowInvalidUTF8(true)); err != nil {
		return 0, short(strings.ToValidUTF8(string(content), "?")), false
	}
	parts := []string{said.Title, said.Message}
	if said.Detail != said.Title {
		parts = append(parts, said.Detail)
	}
	for _, one := range said.Errors {
		parts = append(parts, strings.TrimPrefix(one.Location+": "+one.Message, ": "))
	}
	parts = slices.DeleteFunc(parts, func(part string) bool { return part == "" })
	text = short(strings.Join(parts, "; "))
	if said.Code > 0 {
		text = fmt.Sprintf("%s (code %d)", text, said.Code)
	}
	return said.Code, text, said.Code > 0 || said.Title != "" && said.Status.Kind() == '0'
}

func short(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return "no reason given"
	}
	if runes := []rune(text); len(runes) > maxErrorText {
		return string(runes[:maxErrorText])
	}
	return text
}

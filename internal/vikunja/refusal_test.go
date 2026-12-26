package vikunja

import (
	"net/http"
	"testing"
	"time"
)

func TestPauseOfARefusal(t *testing.T) {
	for _, one := range []struct {
		status int
		after  string
		want   time.Duration
	}{
		{429, "2", 2 * time.Second}, {429, "3600", 5 * time.Second}, {429, "", 0}, {429, "0", 0}, {429, "-1", 0},
		{429, "Fri, 02 Jan 2026 03:04:05 GMT", 0}, {400, "2", 0},
	} {
		response := &http.Response{StatusCode: one.status, Header: http.Header{"Retry-After": {one.after}}}
		if got := refusal(ReadUser, response, nil).pause; got != one.want {
			t.Errorf("%d with %q: got %s, want %s", one.status, one.after, got, one.want)
		}
	}
}

func TestARefusalWithoutATokenStaysReadable(t *testing.T) {
	if got := string(without(Token{}, []byte("not now"))); got != "not now" {
		t.Errorf("got %q", got)
	}
}

package vikunja_test

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// served starts a Vikunja that answers with handler, and returns a call to it.
func served(t *testing.T, timeout time.Duration, handler http.HandlerFunc) *vikunja.Call {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return vikunja.NewClient(server.URL, timeout, nil).Call(vikunja.Token{Name: "VIKUNJA_TOKEN", Value: "secret-value"})
}

func answer(w http.ResponseWriter, status int, body string) {
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body) // A test that misses the body fails on its own.
}

// broken sends these bytes instead of an answer that net/http would write.
func broken(t *testing.T, w http.ResponseWriter, raw string) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	if _, err := io.WriteString(conn, raw); err != nil {
		t.Error(err)
	}
	if err := conn.Close(); err != nil {
		t.Error(err)
	}
}

func TestFailures(t *testing.T) {
	for _, one := range []struct {
		name     string
		write    bool
		handler  http.HandlerFunc
		code     string
		contains string
		requests int
	}{
		{"a refusal with its reasons", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 422, `{"title":"Bad","detail":"no","code":7,"errors":[{"location":"body.x","message":"wrong"}]}`)
		}, "http_422", "(HTTP 422): Bad; no; body.x: wrong (code 7)", 1},
		{"a refusal that is no JSON", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 400, strings.Repeat("x", 100_000))
		}, "http_400", "(HTTP 400): xxx", 1},
		{"a refusal that repeats the token", false, func(w http.ResponseWriter, r *http.Request) {
			answer(w, 400, "cannot take "+r.Header.Get("Authorization"))
		}, "http_400", "cannot take Bearer [token]", 1},
		{"a refusal that repeats the token with JSON escapes", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 400, `{"detail":"cannot take \u0073ecret-value","errors":[{"message":"\u0073\u0065cret\u002dvalue"}]}`)
		}, "http_400", "cannot take [token]; [token]", 1},
		{"a refusal with escapes that cannot be decoded", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 400, `{"detail":"\u0073ecret-value","detail":"twice"}`)
		}, "http_400", `{"detail":"[token]","detail":"twice"}`, 1},
		{"a refusal with escapes that is cut off", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 400, `{"detail":"\u0073ecret-value","rest":"`+strings.Repeat("x", 70<<10)+`"}`)
		}, "http_400", "no reason given", 1},
		{"a refused token with a lost answer", false, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			answer(w, 401, "token secret-val")
		}, "http_401", "(HTTP 401): no reason given. The answer is not in the form of a Vikunja error", 2}, // The read and the test of the token.
		{"a read is tried twice", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 503, "")
		}, "http_503", "no reason given", 2},
		{"a write is tried once", true, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 503, "")
		}, "http_503", "The change may have been made", 1},
		{"a read over the rate limit is tried twice", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 429, "")
		}, "http_429", "no reason given", 2},
		{"a write over the rate limit is tried once", true, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 429, "")
		}, "http_429", "no reason given", 1},
		{"a write that was made, with a reply that is no JSON", true, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 200, "<html>")
		}, "decode", "The change may have been made", 1},
		{"a write without an answer", true, func(http.ResponseWriter, *http.Request) {
			panic(http.ErrAbortHandler)
		}, "network", "The change may have been made", 1},
		{"an answer that repeats the token in a broken header", false, func(w http.ResponseWriter, r *http.Request) {
			broken(t, w, "HTTP/1.1 200 OK\r\nAuthorization "+r.Header.Get("Authorization")+"\r\n\r\n")
		}, "network", "Bearer [token]", 2},
		{"a slow read", false, func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}, "timeout", "no answer in time", 2},
		{"a redirect", false, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/elsewhere")
			answer(w, 302, "")
		}, "redirect", "Set VIKUNJA_URL", 1},
		{"a reply that is too large", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 200, `"`+strings.Repeat("x", 6<<20)+`"`)
		}, "too_large", "more than 5 MiB", 1},
		{"a reply that is no JSON", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 200, "<html>")
		}, "decode", "cannot read", 1},
		{"a reply that repeats the token as a name", false, func(w http.ResponseWriter, r *http.Request) {
			name := r.Header.Get("Authorization")
			answer(w, 200, fmt.Sprintf(`{%q:1,%q:2}`, name, name))
		}, "decode", `duplicate object member name "Bearer [token]"`, 1},
		{"a reply to a write that repeats the token as a name", true, func(w http.ResponseWriter, r *http.Request) {
			name := r.Header.Get("Authorization")
			answer(w, 200, fmt.Sprintf(`{%q:1,%q:2}`, name, name))
		}, "decode", `duplicate object member name "Bearer [token]"`, 1},
		{"a reply that is cut off and repeats the token with escapes", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 200, `{"\u0073ecret-value":{"x":`)
		}, "decode", "cannot read: it is not valid JSON", 1},
		{"a reply that repeats the token and is no UTF-8", false, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 200, "{\"secret-value\":\"\xff\"}")
		}, "decode", "cannot read: it is not valid JSON", 1},
	} {
		t.Run(one.name, func(t *testing.T) {
			requests := make(chan struct{}, 10)
			timeout := 10 * time.Second
			if one.code == "timeout" {
				timeout = time.Second
			}
			call := served(t, timeout, func(w http.ResponseWriter, r *http.Request) {
				requests <- struct{}{}
				if _, err := io.Copy(io.Discard, r.Body); err != nil { // The end of the request is only seen then.
					t.Error(err)
				}
				one.handler(w, r)
			})
			var out any
			var err error
			if one.write {
				err = call.Write(t.Context(), vikunja.CreateLabel, map[string]string{"title": "x"}, &out)
			} else {
				err = call.Get(t.Context(), vikunja.ReadUser, nil, &out)
			}
			var failed *vikunja.Error
			if !errors.As(err, &failed) || failed.Code() != one.code || !strings.Contains(err.Error(), one.contains) {
				t.Errorf("got %#v, want the code %s and the text %q", err, one.code, one.contains)
			}
			if !one.write && strings.Contains(err.Error(), "may have been made") {
				t.Errorf("a read changes nothing: %v", err)
			}
			if strings.Contains(err.Error(), "ecret-val") {
				t.Error("the message shows the token")
			}
			if len(requests) != one.requests {
				t.Errorf("got %d requests, want %d", len(requests), one.requests)
			}
		})
	}
}

func TestTheHintAboutTheVersion(t *testing.T) {
	const hint = `. This server needs Vikunja 2.8.0 or later at VIKUNJA_URL, and running "vikunja-agent-mcp doctor" checks it`
	for _, one := range []struct {
		name   string
		route  vikunja.Route
		status int
		body   string
		code   string
		hint   bool
	}{
		{"no list of projects", vikunja.ListProjects, 404, `{"message":"Not Found"}`, "http_404", true},
		{"no test of the token", vikunja.Route{Method: "GET", Path: "/token/test"}, 404, "", "http_404", true},
		{"a web page", vikunja.ListProjects, 200, "\n <!doctype html>", "decode", true},
		{"a missing task", vikunja.ReadTask.With(7), 404, `{"message":"Not Found"}`, "http_404", false},
		{"a missing project", vikunja.ReadProject.With(7), 404, `{"message":"Not Found"}`, "http_404", false},
		{"the views of a missing project", vikunja.ListViews.With(7), 404, `{"message":"Not Found"}`, "http_404", false},
		{"other text that is no JSON", vikunja.ListProjects, 200, "busy", "decode", false},
		{"a web page with a byte order mark", vikunja.ListProjects, 200, "\ufeff<!doctype html>", "decode", true},
		{"an error number of Vikunja", vikunja.ListProjects, 404, `{"title":"Not Found","code":3001}`, "http_404", false},
		{"a new project in a missing one", vikunja.CreateProject, 404,
			`{"title":"Not Found","detail":"This project does not exist.","code":3001}`, "http_404", false},
		{"a write without an error number", vikunja.CreateProject, 404, `{"message":"Not Found"}`, "http_404", false},
	} {
		t.Run(one.name, func(t *testing.T) {
			call := served(t, 10*time.Second, func(w http.ResponseWriter, _ *http.Request) { answer(w, one.status, one.body) })
			var out any
			var err error
			if one.route.Method == http.MethodGet {
				err = call.Get(t.Context(), one.route, nil, &out)
			} else {
				err = call.Write(t.Context(), one.route, map[string]int{"parent_project_id": 7}, &out)
			}
			failed, ok := errors.AsType[*vikunja.Error](err)
			if !ok || failed.Code() != one.code || strings.HasSuffix(failed.Message, hint) != one.hint {
				t.Fatalf("got %v", err)
			}
			want := "Vikunja " + one.route.String() + " failed (HTTP 404): Not Found"
			if strings.Contains(one.body, "detail") {
				want += "; This project does not exist."
			}
			if strings.Contains(one.body, "code") {
				want += " (code 3001)"
			}
			if !one.hint && one.status == 404 && failed.Message != want {
				t.Errorf("got %q, want %q", failed.Message, want)
			}
		})
	}
}

func TestWritesWithoutAReply(t *testing.T) {
	for _, method := range []string{"POST", "PATCH", "PUT", "DELETE"} {
		for _, one := range []struct {
			status     int
			body, code string
		}{{500, "", "http_500"}, {200, "<html>Maintenance</html>", "decode"}, {200, "", ""}, {204, "", ""}, {200, "{}", ""}} {
			call := served(t, 10*time.Second, func(w http.ResponseWriter, _ *http.Request) { answer(w, one.status, one.body) })
			err := call.Write(t.Context(), vikunja.Route{Method: method, Path: "/tasks/7"}, nil, nil)
			if one.code == "" {
				if err != nil {
					t.Errorf("%s with %d %q: %v", method, one.status, one.body, err)
				}
				continue
			}
			var failed *vikunja.Error
			if !errors.As(err, &failed) || failed.Code() != one.code ||
				!strings.HasSuffix(err.Error(), "The change may have been made; read before you try again") {
				t.Errorf("%s with %d %q: got %v", method, one.status, one.body, err)
			}
		}
	}
}

// The caller frees the task when Write returns, so that must not be before Vikunja is done.
func TestCancelledWriteWaitsForTheAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var requests atomic.Int32
	var done atomic.Bool
	call := served(t, 10*time.Second, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		cancel()
		time.Sleep(50 * time.Millisecond)
		done.Store(true)
		answer(w, 200, "{}")
	})
	if err := call.Write(ctx, vikunja.CreateLabel, map[string]string{"title": "x"}, nil); err != nil || !done.Load() {
		t.Errorf("got %v, and done is %t", err, done.Load())
	}
	err := call.Write(ctx, vikunja.CreateLabel, map[string]string{"title": "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "before POST /labels was sent") || requests.Load() != 1 {
		t.Errorf("got %v after %d requests", err, requests.Load())
	}
}

func TestSentCountsWhatStarts(t *testing.T) {
	call := served(t, time.Second, func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusBadGateway, `{}`)
	})
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for _, one := range []struct {
		ctx  context.Context
		want int64
	}{{ended, 0}, {t.Context(), 2}} { // A read is repeated once.
		if err := call.Get(one.ctx, vikunja.ReadUser, nil, new(vikunja.User)); err == nil || call.Sent() != one.want {
			t.Errorf("got %v and %d requests, want an error and %d", err, call.Sent(), one.want)
		}
	}
}

func TestDeadlineEndsTheRetry(t *testing.T) {
	call := served(t, 10*time.Second, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	var out any
	err := call.Get(ctx, vikunja.ReadUser, nil, &out)
	if err == nil || !strings.Contains(err.Error(), "deadline") || time.Since(started) > 5*time.Second {
		t.Errorf("got %v after %s", err, time.Since(started))
	}
}

func TestARateLimitIsWaitedFor(t *testing.T) {
	for _, one := range []struct {
		name     string
		after    string
		deadline time.Duration
		requests int32
	}{
		{"for as long as it asks", "1", time.Minute, 2},
		{"but not beyond the deadline", "4", 3 * time.Second, 1},
	} {
		t.Run(one.name, func(t *testing.T) {
			var requests atomic.Int32
			call := served(t, 10*time.Second, func(w http.ResponseWriter, _ *http.Request) {
				if requests.Add(1) == 1 {
					w.Header().Set("Retry-After", one.after)
					answer(w, 429, "")
					return
				}
				answer(w, 200, "{}")
			})
			ctx, cancel := context.WithTimeout(t.Context(), one.deadline)
			defer cancel()
			started := time.Now()
			var out any
			err := call.Get(ctx, vikunja.ReadUser, nil, &out)
			took := time.Since(started)
			if requests.Load() != one.requests || (err == nil) != (one.requests == 2) {
				t.Errorf("got %v after %d requests", err, requests.Load())
			}
			if waited := took >= time.Second; waited != (one.requests == 2) {
				t.Errorf("it took %s", took)
			}
		})
	}
}

func TestCertificateOfAPrivateAuthority(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { answer(w, 200, "{}") }))
	server.Config.ErrorLog = log.New(io.Discard, "", 0) // It logs each handshake that the client ends.
	server.StartTLS()
	defer server.Close()
	known := x509.NewCertPool()
	known.AddCert(server.Certificate())
	for _, one := range []struct {
		name  string
		roots *x509.CertPool
		taken bool
	}{{"the authorities of the host", nil, false}, {"another authority", x509.NewCertPool(), false}, {"its own authority", known, true}} {
		var out any
		err := vikunja.NewClient(server.URL, 10*time.Second, one.roots).Call(vikunja.Token{}).Get(t.Context(), vikunja.ReadUser, nil, &out)
		if one.taken && err != nil || !one.taken && (err == nil || !strings.Contains(err.Error(), "set VIKUNJA_CA_FILE")) {
			t.Errorf("%s: got %v", one.name, err)
		}
	}
}

func TestRefusedToken(t *testing.T) {
	for _, one := range []struct {
		name, held string // held is the reply about the token, or "" when it is refused there too.
		contains   string
	}{
		{"a token without the permission", `{"permissions":{"tasks":["read_one"]}}`, "is valid but lacks the permission tasks_comments.read_all"},
		{"an unknown token", "", "is not valid: it is wrong, expired or disabled"},
		{"a token that cannot be tested", "<html>", "is not valid or lacks the permission tasks.read_one and tasks_comments.read_all"},
		{"an answer of another service", `{"status":"ok"}`, "is not valid or lacks the permission tasks.read_one and tasks_comments.read_all"},
		{"a null answer", "null", "is not valid or lacks the permission tasks.read_one and tasks_comments.read_all"},
		{"an empty permission map", `{"permissions":{}}`, "is valid but lacks the permission tasks.read_one and tasks_comments.read_all"},
		{"a null permission map", `{"permissions":null}`, "is valid but lacks the permission tasks.read_one and tasks_comments.read_all"},
	} {
		t.Run(one.name, func(t *testing.T) {
			var requests atomic.Int32
			call := served(t, 10*time.Second, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path == "/api/v2/token/test" && one.held != "" {
					answer(w, 200, one.held)
					return
				}
				answer(w, 401, `{"code":11,"message":"invalid token"}`)
			})
			var out any
			err := call.Get(t.Context(), vikunja.ReadTask.With(3), map[string][]string{"expand": {"comments"}}, &out)
			if err == nil || !strings.Contains(err.Error(), one.contains) || !strings.Contains(err.Error(), "restart the server") {
				t.Errorf("got %v, want %q and what to do", err, one.contains)
			}
			if requests.Load() != 2 { // The read and the test of the token.
				t.Errorf("got %d requests", requests.Load())
			}
		})
	}
}

func TestReadAll(t *testing.T) {
	page := func(items string, page, perPage, total, pages int) string {
		return fmt.Sprintf(`{"items":[%s],"page":%d,"per_page":%d,"total":%d,"total_pages":%d}`, items, page, perPage, total, pages)
	}
	for _, one := range []struct {
		name  string
		pages []string
		rows  int
		err   string
	}{
		{"one page", []string{page(`{"id":1},{"id":2}`, 1, 50, 2, 1)}, 2, ""},
		{"nothing", []string{page(``, 1, 50, 0, 0)}, 0, ""},
		{"a server with smaller pages", []string{page(`{"id":1},{"id":2}`, 1, 2, 3, 2), page(`{"id":3}`, 2, 2, 3, 2)}, 3, ""},
		{"pseudo rows do not count", []string{page(`{"id":1},{"id":-1}`, 1, 50, 1, 1)}, 1, ""},
		{"a list that changed meanwhile", []string{page(`{"id":1},{"id":2}`, 1, 2, 3, 2), page(`{"id":2}`, 2, 2, 3, 2)}, 0, "changed meanwhile"},
		{"no rows at all", []string{`{"page":1,"per_page":50,"total":0,"total_pages":0}`}, 0, "no list of rows"},
		{"no total", []string{`{"items":[],"page":1,"per_page":50,"total_pages":0}`}, 0, "no usable total"},
		{"fewer rows than the total", []string{page(`{"id":1}`, 1, 50, 2, 1)}, 0, "do not match"},
		{"another page", []string{page(`{"id":1}`, 2, 50, 1, 1)}, 0, "not the page"},
		{"a row without an id", []string{page(`{"title":"x"}`, 1, 50, 1, 1)}, 0, "without an id"},
		{"the same row twice", []string{page(`{"id":1},{"id":1}`, 1, 50, 2, 1)}, 0, "without an id"},
	} {
		t.Run(one.name, func(t *testing.T) {
			var requests atomic.Int32
			call := served(t, 10*time.Second, func(w http.ResponseWriter, _ *http.Request) {
				answer(w, 200, one.pages[min(int(requests.Add(1)), len(one.pages))-1])
			})
			rows, err := vikunja.ReadAll[vikunja.Label](t.Context(), call, vikunja.ListLabels, nil)
			if one.err != "" {
				if err == nil || !strings.Contains(err.Error(), one.err) {
					t.Errorf("got %v, want %q", err, one.err)
				}
				return
			}
			if err != nil || len(rows) != one.rows {
				t.Errorf("got %d rows and %v, want %d", len(rows), err, one.rows)
			}
		})
	}
}

func TestClientInfo(t *testing.T) {
	t.Run("valid_without_authorization_header", func(t *testing.T) {
		type seenRequest struct {
			method  string
			path    string
			sawAuth bool
		}
		seen := make(chan seenRequest, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, sawAuth := r.Header["Authorization"]
			seen <- seenRequest{method: r.Method, path: r.URL.Path, sawAuth: sawAuth}
			answer(w, http.StatusOK, `{"version":"v2.9.1","frontend_url":"https://example.invalid"}`)
		}))
		t.Cleanup(server.Close)

		info, err := vikunja.NewClient(server.URL, 5*time.Second, nil).Info(t.Context())
		if err != nil {
			t.Fatalf("Info returned error: %v", err)
		}
		if info.Version != "v2.9.1" {
			t.Errorf("Version=%q, want %q", info.Version, "v2.9.1")
		}
		req := <-seen
		if req.method != http.MethodGet || req.path != "/api/v1/info" {
			t.Errorf("got %s %s, want GET /api/v1/info", req.method, req.path)
		}
		if req.sawAuth {
			t.Error("Info must not send an Authorization header")
		}
	})

	t.Run("empty_version_is_unreadable", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			answer(w, http.StatusOK, `{}`)
		}))
		t.Cleanup(server.Close)

		_, err := vikunja.NewClient(server.URL, 5*time.Second, nil).Info(t.Context())
		failed, ok := errors.AsType[*vikunja.Error](err)
		if !ok || failed.Kind != vikunja.Unreadable {
			t.Fatalf("got %#v, want Unreadable error", err)
		}
	})

	t.Run("redirect_refused", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/elsewhere")
			answer(w, http.StatusFound, "")
		}))
		t.Cleanup(server.Close)

		_, err := vikunja.NewClient(server.URL, 5*time.Second, nil).Info(t.Context())
		failed, ok := errors.AsType[*vikunja.Error](err)
		if !ok || failed.Kind != vikunja.Redirect {
			t.Fatalf("got %#v, want Redirect error", err)
		}
	})

	t.Run("http_500_without_retry", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			answer(w, http.StatusInternalServerError, `{"message":"boom"}`)
		}))
		t.Cleanup(server.Close)

		_, err := vikunja.NewClient(server.URL, 5*time.Second, nil).Info(t.Context())
		failed, ok := errors.AsType[*vikunja.Error](err)
		if !ok || failed.Kind != vikunja.Refused || failed.Status != http.StatusInternalServerError {
			t.Fatalf("got %#v, want http_500 error", err)
		}
		if got := requests.Load(); got != 1 {
			t.Errorf("got %d requests, want 1", got)
		}
	})

	t.Run("http_401_does_not_call_token_test", func(t *testing.T) {
		var mu sync.Mutex
		var paths []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			mu.Unlock()
			answer(w, http.StatusUnauthorized, `{"message":"unauthorized"}`)
		}))
		t.Cleanup(server.Close)

		_, err := vikunja.NewClient(server.URL, 5*time.Second, nil).Info(t.Context())
		server.Close()
		failed, ok := errors.AsType[*vikunja.Error](err)
		if !ok || failed.Kind != vikunja.Refused || failed.Status != http.StatusUnauthorized {
			t.Fatalf("got %#v, want http_401 error", err)
		}
		mu.Lock()
		got := append([]string(nil), paths...)
		mu.Unlock()
		if len(got) != 1 || got[0] != "/api/v1/info" {
			t.Errorf("got requests %v, want only [/api/v1/info]", got)
		}
	})

	t.Run("retries_once_on_503", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if requests.Add(1) == 1 {
				answer(w, http.StatusServiceUnavailable, "")
				return
			}
			answer(w, http.StatusOK, `{"version":"2.8.0"}`)
		}))
		t.Cleanup(server.Close)

		info, err := vikunja.NewClient(server.URL, 5*time.Second, nil).Info(t.Context())
		if err != nil || info.Version != "2.8.0" || requests.Load() != 2 {
			t.Fatalf("got info=%+v err=%v requests=%d", info, err, requests.Load())
		}
	})
}

func TestTokenPermissions(t *testing.T) {
	t.Run("returns_permissions_map", func(t *testing.T) {
		call := served(t, 5*time.Second, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v2/token/test" {
				t.Errorf("unexpected path %s", r.URL.Path)
			}
			answer(w, http.StatusOK, `{"permissions":{"other":["user"],"tasks":["read_one","read_all"]}}`)
		})

		perms, err := call.TokenPermissions(t.Context())
		if err != nil {
			t.Fatalf("TokenPermissions returned error: %v", err)
		}
		if len(perms) != 2 || len(perms["other"]) != 1 || perms["other"][0] != "user" || len(perms["tasks"]) != 2 {
			t.Errorf("got permissions %v", perms)
		}
	})

	t.Run("unreadable_permissions_do_not_show_the_token", func(t *testing.T) {
		call := served(t, 5*time.Second, func(w http.ResponseWriter, r *http.Request) {
			answer(w, http.StatusOK, fmt.Sprintf(`{"permissions":{%q:5}}`, r.Header.Get("Authorization")))
		})

		_, err := call.TokenPermissions(t.Context())
		if err == nil || !strings.Contains(err.Error(), "/Bearer [token]") || strings.Contains(err.Error(), "secret-value") {
			t.Errorf("got %v", err)
		}
	})

	t.Run("401_sets_token_invalid", func(t *testing.T) {
		call := served(t, 5*time.Second, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, http.StatusUnauthorized, `{"code":11,"message":"invalid token"}`)
		})

		perms, err := call.TokenPermissions(t.Context())
		failed, ok := errors.AsType[*vikunja.Error](err)
		if perms != nil || !ok || failed.Status != http.StatusUnauthorized || failed.Reason != vikunja.TokenInvalid {
			t.Fatalf("got perms=%v err=%#v, want TokenInvalid 401", perms, err)
		}
	})
}

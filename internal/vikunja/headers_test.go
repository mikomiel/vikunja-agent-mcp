package vikunja_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

const headerSecret = `synthetic+gate/"key"&more`

var gateHeaders = []vikunja.Header{{Name: "Cf-Access-Client-Id", Value: "synthetic-id.access"}, {Name: "Cf-Access-Client-Secret", Value: headerSecret}}

func behindGate(t *testing.T, handler http.HandlerFunc) *vikunja.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return vikunja.NewClient(server.URL, 5*time.Second, nil, gateHeaders...)
}

func TestEveryRequestCarriesTheHeaders(t *testing.T) {
	seen := map[string]bool{}
	client := behindGate(t, func(w http.ResponseWriter, r *http.Request) {
		for _, header := range gateHeaders {
			if got := r.Header.Values(header.Name); len(got) != 1 || got[0] != header.Value {
				t.Errorf("%s got %s %q", r.URL.Path, header.Name, got)
			}
		}
		seen[r.Method+" "+r.URL.Path] = true
		if _, sent := r.Header["Authorization"]; sent == (r.URL.Path == "/api/v1/info") {
			t.Errorf("%s: Authorization is sent: %t", r.URL.Path, sent)
		}
		answer(w, 200, `{"version":"2.9.1","permissions":{}}`)
	})
	call := client.Call(vikunja.Token{Name: "VIKUNJA_TOKEN", Value: "secret-value"})
	_, infoErr := client.Info(t.Context())
	err := errors.Join(infoErr, call.CheckToken(t.Context()), call.Get(t.Context(), vikunja.ReadUser, nil, new(any)),
		call.Write(t.Context(), vikunja.CreateLabel, map[string]string{"title": "x"}, nil))
	if err != nil || len(seen) != 4 {
		t.Errorf("got %v after %v", err, seen)
	}
}

// A proxy can also repeat only the part of the value that it checks.
func TestNoErrorShowsAPartOfAHeader(t *testing.T) {
	for _, one := range []struct{ value, shown, want string }{
		{"Bearer synthetic+gate/key==", "synthetic+gate/key==", "[token]"},
		{"Bearer synthetic+gate/key==", "synthetic%2Bgate/key%3D%3D", "[token]"},
		{"Bearer synthetic+gate/key==", "Bearer", "Bearer"},
		{"lang=en; gate=synthetic-cookie", "synthetic-cookie", "[token]"},
		{"lang=en; gate=synthetic-cookie", "lang en", "lang en"},
		{`gate="synthetic-cookie"; lang=en`, "synthetic-cookie", "[token]"},
		{`gate="synthetic+cookie"`, "synthetic%2Bcookie", "[token]"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 403, "<p>no entry for "+one.shown+" here</p>")
		}))
		client := vikunja.NewClient(server.URL, 5*time.Second, nil, vikunja.Header{Name: "X-Gate", Value: one.value})
		_, err := client.Info(t.Context())
		server.Close()
		if err == nil || !strings.Contains(err.Error(), "no entry for "+one.want+" here") {
			t.Errorf("%q of %q: got %v", one.shown, one.value, err)
		}
	}
}

// A proxy can repeat the request in an error page, in the spelling of a page, of JSON or of an address.
func TestNoErrorShowsTheValueOfAHeader(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"text": func(w http.ResponseWriter, _ *http.Request) { answer(w, 400, "cannot take "+headerSecret) },
		"JSON": func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 403, fmt.Sprintf(`{"message":%q}`, headerSecret))
		},
		"JSON with escapes": func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 401, `{"message":"\u0073ynthetic+gate\/\u0022key\u0022\u0026more"}`)
		},
		"a web page": func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 403, "<p>synthetic+gate/&#34;key&#34;&amp;more</p>")
		},
		"an unreadable reply": func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 200, fmt.Sprintf(`{%q:1,%q:2}`, headerSecret, headerSecret))
		},
		"an address in a page": func(w http.ResponseWriter, _ *http.Request) {
			answer(w, 403, `<a href="/login?next=synthetic%2bgate%2f%22key%22%26more">`)
		},
		"a broken header": func(w http.ResponseWriter, _ *http.Request) {
			broken(t, w, "HTTP/1.1 200 OK\r\nsynthetic-id.access\r\n\r\n")
		},
		"a redirect": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://login.example.com/synthetic%2Bgate%2F%22key%22%26more/x")
			answer(w, 302, "")
		},
		"a redirect with an address inside": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://login.example.com/synthetic%252Bgate%252F%2522key%2522%2526more/x")
			answer(w, 302, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			client := behindGate(t, handler)
			_, infoErr := client.Info(t.Context())
			call := client.Call(vikunja.Token{Name: "VIKUNJA_TOKEN", Value: "secret-value"})
			for _, err := range []error{infoErr, call.Get(t.Context(), vikunja.ReadUser, nil, new(any)), call.CheckToken(t.Context())} {
				if err == nil || strings.Contains(err.Error(), "synthetic") || strings.Contains(err.Error(), "more<") {
					t.Errorf("got %v", err)
				}
				if err != nil && !strings.Contains(err.Error(), "[token]") && name != "an unreadable reply" {
					t.Errorf("the answer is not in the message: %v", err)
				}
			}
		})
	}
}

// The shown path is unescaped and cut, and neither may leave a part of a value.
func TestARedirectShowsNoPartOfAHeader(t *testing.T) {
	for _, value := range []string{"synthetic?gate", "synthetic#gate", "synthetic%41gate"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://login.example.com/"+url.PathEscape(value)+"/x")
			w.WriteHeader(302)
		}))
		client := vikunja.NewClient(server.URL, 5*time.Second, nil, vikunja.Header{Name: "X-Gate", Value: value})
		_, err := client.Info(t.Context())
		server.Close()
		if err == nil || !strings.Contains(err.Error(), "https://login.example.com/[token]/x, which") {
			t.Errorf("%s: got %v", value, err)
		}
	}
}

// Go refuses such an address itself, and its error quotes all of it.
func TestAnUnreadableRedirectIsNotQuoted(t *testing.T) {
	client := behindGate(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://login.example.com/%zz?session=private")
		w.WriteHeader(302)
	})
	if _, err := client.Info(t.Context()); err == nil || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), "redirects to an address that cannot be read") {
		t.Errorf("got %v", err)
	}
}

// A value of a few letters is no secret, and without it nobody could read a message.
func TestAShortHeaderValueIsNotHidden(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { answer(w, 401, `{"code":11,"message":"no"}`) }))
	defer server.Close()
	client := vikunja.NewClient(server.URL, 5*time.Second, nil, vikunja.Header{Name: "X-Env", Value: "1"})
	err := client.Call(vikunja.Token{Name: "VIKUNJA_TOKEN", Value: "secret-value"}).CheckToken(t.Context())
	if failed, ok := errors.AsType[*vikunja.Error](err); !ok || failed.Number != 11 || failed.Reason != vikunja.TokenInvalid {
		t.Errorf("got %#v", err)
	}
}

func TestARefusalOfAProxyIsNotBlamedOnTheToken(t *testing.T) {
	const invalid, hint = "is not valid: it is wrong", "a proxy or a login page in front of Vikunja may have refused the request"
	ours := `{"code":11,"message":"invalid token"}`
	for _, one := range []struct {
		name         string
		status       int
		body, tested string // tested is the reply about the token, or "" for the same answer again.
		reason       string
		contains     string
		absent       string
	}{
		{"oauth2-proxy", 401, `{}`, "", vikunja.ReasonUnknown, hint, invalid},
		{"a login page", 401, "<html>Sign in", "", vikunja.ReasonUnknown, hint, invalid},
		{"a gateway with words", 401, `{"message":"Unauthorized","status":"error"}`, "", vikunja.ReasonUnknown, hint, invalid},
		{"a gateway that repeats the status", 401, `{"code":401,"message":"Unauthorized"}`, "", vikunja.ReasonUnknown, hint, invalid},
		{"a proxy names both causes", 401, `{}`, "", vikunja.ReasonUnknown, "Without such a proxy, the API token VIKUNJA_TOKEN is not valid or lacks the permission other.user", invalid},
		{"a proxy that refuses one path", 401, `{}`, `{"permissions":{"other":["user"]}}`, vikunja.ReasonUnknown, hint, "lacks the permission"},
		{"a permission that is missing", 401, `{}`, `{"permissions":{}}`, vikunja.PermissionMissing, "lacks the permission other.user", hint},
		{"Vikunja", 401, ours, "", vikunja.TokenInvalid, invalid, hint},
		{"a 403 page", 403, "<html>Forbidden", "", "", hint, invalid},
		{"a 403 of Vikunja with a code", 403, `{"title":"Forbidden","detail":"no","code":1}`, "", "", "no", hint},
		{"a 403 of Vikunja without one", 403, `{"title":"Forbidden","status":403,"detail":"no"}`, "", "", "no", hint},
	} {
		t.Run(one.name, func(t *testing.T) {
			call := served(t, 5*time.Second, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v2/token/test" && one.tested != "" {
					answer(w, 200, one.tested)
					return
				}
				answer(w, one.status, one.body)
			})
			err := call.Get(t.Context(), vikunja.ReadUser, nil, new(any))
			failed, ok := errors.AsType[*vikunja.Error](err)
			if !ok || failed.Reason != one.reason || !strings.Contains(failed.Message, one.contains) || strings.Contains(failed.Message, one.absent) {
				t.Errorf("got %#v", err)
			}
			if one.tested != "" {
				return
			}
			failed, ok = errors.AsType[*vikunja.Error](call.CheckToken(t.Context()))
			if ok && failed.Status == 401 && failed.Reason != one.reason {
				t.Errorf("the test of the token got %#v", failed)
			}
		})
	}
}

func TestARedirectNamesItsTarget(t *testing.T) {
	const proxy = "VIKUNJA_HEADERS_FILE"
	for _, one := range []struct {
		name, location, contains string
		proxy                    bool
	}{
		{"a login page", "https://alex:private@login.example.com/cdn-cgi/access/login?kid=private#private",
			"(HTTP 302) to https://login.example.com/cdn-cgi/access/login, which", true},
		{"a path of the same host", "/vikunja/?private", "/vikunja/, which", false},
		{"no address", "", "(HTTP 302), which", false},
		{"no web address", "mailto:private", "(HTTP 302), which", false},
		{"a query inside of the path", "https://login.example.com/to%3Fsession=private", "/to, which", true},
		{"control characters", "https://login.example.com/%1b%5b2J%0a", "/?[2J?, which", true},
		{"a long path", "https://login.example.com/" + strings.Repeat("x", 5000), "xxx..., which", true},
	} {
		t.Run(one.name, func(t *testing.T) {
			call := served(t, 5*time.Second, func(w http.ResponseWriter, _ *http.Request) {
				if one.location != "" {
					w.Header().Set("Location", one.location)
				}
				w.WriteHeader(302)
				_, _ = io.WriteString(w, "")
			})
			err := call.Get(t.Context(), vikunja.ReadUser, nil, new(any))
			if err == nil || !strings.Contains(err.Error(), one.contains) || !strings.Contains(err.Error(), "Set VIKUNJA_URL to the final address") ||
				strings.Contains(err.Error(), proxy) != one.proxy || strings.Contains(err.Error(), "private") || len(err.Error()) > 700 {
				t.Errorf("got %v", err)
			}
		})
	}
}

func TestALoginPageWithStatus200IsNamed(t *testing.T) {
	call := served(t, 5*time.Second, func(w http.ResponseWriter, _ *http.Request) { answer(w, 200, "<!doctype html>Sign in") })
	for _, err := range []error{call.Get(t.Context(), vikunja.ReadUser, nil, new(any)), call.CheckToken(t.Context())} {
		if err == nil || !strings.Contains(err.Error(), "login page of a proxy") || !strings.Contains(err.Error(), "VIKUNJA_HEADERS_FILE") ||
			!strings.Contains(err.Error(), "needs Vikunja 2.8.0") {
			t.Errorf("got %v", err)
		}
	}
}

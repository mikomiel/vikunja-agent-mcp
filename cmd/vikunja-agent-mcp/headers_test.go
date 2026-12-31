package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every command that reaches Vikunja goes through the gate, and no output shows what opens it.
func TestTheHeadersReachVikunjaAndNoOutput(t *testing.T) {
	const id, secret = "synthetic-id.access", "synthetic-gate-secret"
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("CF-Access-Client-Id") != id || r.Header.Get("CF-Access-Client-Secret") != secret {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{}`)
			return
		}
		switch r.URL.Path {
		case "/api/v1/info":
			fmt.Fprint(w, `{"version":"2.9.1"}`)
		case "/api/v2/token/test":
			fmt.Fprint(w, doctorTestWorkflowPerms)
		case "/api/v2/user":
			fmt.Fprintf(w, `{"id":1,"username":%q}`, secret)
		default: // Also a proxy that repeats the request in what looks like a project.
			fmt.Fprintf(w, `{"items":[{"id":1,"title":%q}],"page":1,"per_page":50,"total":1,"total_pages":1}`, id)
		}
	}))
	t.Cleanup(gate.Close)
	settings := map[string]string{"VIKUNJA_URL": gate.URL, "VIKUNJA_TOKEN": "synthetic-token"}
	run := func(command func(out, err *strings.Builder) int, want int) string {
		t.Helper()
		var stdout, stderr strings.Builder
		if code := command(&stdout, &stderr); code != want {
			t.Errorf("got code %d: %s%s", code, &stdout, &stderr)
		}
		return stdout.String() + stderr.String()
	}
	doctor := func(args ...string) func(out, err *strings.Builder) int {
		return func(out, err *strings.Builder) int { return runDoctor(t.Context(), args, from(settings), out, err) }
	}
	if text := run(doctor(), 1); !strings.Contains(text, "present=true valid=unknown") || strings.Contains(text, "is not valid") {
		t.Errorf("without the headers: %s", text)
	}
	if text := run(doctor("--json"), 1); !strings.Contains(text, `"token_valid":null`) {
		t.Errorf("without the headers: %s", text)
	}
	settings["VIKUNJA_HEADERS_FILE"] = write(t, "headers", "CF-Access-Client-Id: "+id+"\nCF-Access-Client-Secret: "+secret+"\n")
	outputs := []string{
		run(doctor(), 0), run(doctor("--json"), 0),
		run(func(out, err *strings.Builder) int { return runCheckConfig(nil, from(settings), out, err) }, 0),
	}
	run(func(out, err *strings.Builder) int { return runReady(t.Context(), nil, from(settings), out, err) }, 0)
	if !strings.Contains(outputs[0], "extra headers: Cf-Access-Client-Id, Cf-Access-Client-Secret (values not shown)") ||
		!strings.Contains(outputs[1], `"headers":["Cf-Access-Client-Id","Cf-Access-Client-Secret"]`) {
		t.Errorf("doctor does not name the headers: %s%s", outputs[0], outputs[1])
	}
	for _, text := range outputs {
		if strings.Contains(text, id) || strings.Contains(text, secret) {
			t.Errorf("shows a secret: %s", text)
		}
	}
}

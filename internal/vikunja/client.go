// Package vikunja is the connection to the Vikunja API, version 2.
//
// A Client lives as long as the server. Each tool call opens one Call, which writes with one token.
// The client connects directly: it follows no redirect and uses no proxy, so a token and the headers
// for a proxy in front of Vikunja reach the configured address and nothing else.
package vikunja

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
)

const (
	maxBody      = 5 << 20
	maxErrorBody = 64 << 10
	retryPause   = 250 * time.Millisecond
	maxPause     = 5 // Seconds of a Retry-After that a read waits.
)

// The oldest Vikunja that this server supports.
const (
	MinMajor = 2
	MinMinor = 8
	MinPatch = 0
)

// DoctorHint ends the message of needsVikunja. doctor leaves it out of its own report.
const DoctorHint = `, and running "vikunja-agent-mcp doctor" checks it`

// proxyHeaders says what lets this server pass a proxy that asks for a login.
const proxyHeaders = "If Vikunja is behind an access proxy, VIKUNJA_HEADERS_FILE (or VIKUNJA_HEADERS) has to hold the headers that the proxy asks for"

// proxyRefused ends a message about a 401 or 403 that nothing shows to be of Vikunja.
const proxyRefused = ". The answer is not in the form of a Vikunja error, so a proxy or a login page in front of Vikunja may have refused the request. " +
	proxyHeaders

// needsVikunja ends a message about an answer that an older Vikunja or a wrong address gives.
func needsVikunja() string {
	return fmt.Sprintf(". This server needs Vikunja %d.%d.%d or later at VIKUNJA_URL", MinMajor, MinMinor, MinPatch) +
		DoctorHint
}

// Client is what the calls of one server share.
type Client struct {
	base    string
	timeout time.Duration
	headers []Header
	http    *http.Client
}

// NewClient returns a client for the Vikunja at base. One request takes at most timeout.
// The certificate of Vikunja has to come from one of roots, or, when that is nil, from an authority
// that this host trusts. Every request carries headers.
func NewClient(base string, timeout time.Duration, roots *x509.CertPool, headers ...Header) *Client {
	return &Client{
		base:    base,
		timeout: timeout,
		headers: headers,
		http: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig:     &tls.Config{RootCAs: roots},
				TLSHandshakeTimeout: timeout,
				IdleConnTimeout:     90 * time.Second,
				MaxIdleConnsPerHost: 12 * maxAhead, // So that 12 calls at once keep their connections.
				ForceAttemptHTTP2:   true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Token is an API token and the name of the secret, which is safe to show.
type Token struct {
	Name  string
	Value string
}

// Call makes the requests of one tool call. The context of each request holds the deadline.
type Call struct {
	client  *Client
	token   Token
	secrets secrets
	write   Outcome // Of the last write, and NotSent after one that succeeded.
	wrote   bool    // A write has succeeded,
	inStep  bool    // and one of the step that is under way.
	unsure  bool    // The call went on after a write that may have been made.
	// answered is the time that the last answer states. Several reads can be under way.
	answered atomic.Pointer[time.Time]
	sent     atomic.Int64
}

// Sent is how many requests the call has started so far, those that were repeated or failed among
// them. A read that the call no longer waits for can start another one later.
func (c *Call) Sent() int64 { return c.sent.Load() }

// Now is the time by the clock of Vikunja, as its last answer states it, or else that of this host.
func (c *Call) Now() time.Time {
	if at := c.answered.Load(); at != nil {
		return *at
	}
	return time.Now()
}

// Outcome is what is known about a write that failed.
type Outcome string

const (
	NotSent   Outcome = "not_sent"
	Denied    Outcome = "refused"
	MaybeMade Outcome = "maybe_made"
)

// Outcome says what the step at which a call failed did to Vikunja, and whether any write succeeded.
// Only one goroutine of a call may write.
func (c *Call) Outcome() (step Outcome, wrote bool) {
	if c.inStep || c.unsure {
		return MaybeMade, c.wrote
	}
	return cmp.Or(c.write, NotSent), c.wrote
}

// Step says that the next step of the call starts. Without it, what was written before counts as a
// part of the step that fails.
func (c *Call) Step() { c.inStep = false }

// Settled says that the call goes on after a write that failed, so that a later failure is not about a
// refusal. A write that may have been made stays unknown to the end of the call.
func (c *Call) Settled() {
	c.unsure = c.unsure || c.write == MaybeMade
	c.write = NotSent
}

func (c *Client) Call(token Token) *Call {
	return &Call{client: c, token: token, secrets: c.secrets(token)}
}

// ServerInfo is the public instance metadata returned by GET /api/v1/info.
type ServerInfo struct {
	Version string `json:"version"`
}

var infoRoute = Route{Method: http.MethodGet, Path: "/api/v1/info"}

// Info reads public instance metadata from GET /api/v1/info without sending an Authorization header.
// After a failure that may pass, it asks once more, unless ctx ends before that.
func (c *Client) Info(ctx context.Context) (ServerInfo, error) {
	var info ServerInfo
	err := c.getWithRetry(ctx, c.secrets(Token{}), infoRoute, nil, func(ctx context.Context, route Route, query url.Values) ([]byte, error) {
		return c.do(ctx, "", Token{}, false, route, query, nil, nil)
	}, &info)
	if err != nil {
		return ServerInfo{}, err
	}
	info.Version = strings.TrimSpace(info.Version)
	if info.Version == "" {
		return ServerInfo{}, &Error{
			Kind:    Unreadable,
			Message: fmt.Sprintf("Vikunja answered %s without a version", infoRoute),
		}
	}
	return info, nil
}

// Get reads a route into out. Rich text comes as the HTML that Vikunja stores. After a failure that may
// pass, it asks once more, unless the call ends before that.
func (c *Call) Get(ctx context.Context, route Route, query url.Values, out any) error {
	return c.client.getWithRetry(ctx, c.secrets, route, query, func(ctx context.Context, route Route, query url.Values) ([]byte, error) {
		return c.request(ctx, route, query, nil)
	}, out)
}

func (c *Client) getWithRetry(ctx context.Context, hidden secrets, route Route, query url.Values,
	fetch func(context.Context, Route, url.Values) ([]byte, error), out any,
) error {
	content, err := fetch(ctx, route, query)
	if failed, ok := errors.AsType[*Error](err); ok && failed.transient() {
		pause := cmp.Or(failed.pause, retryPause)
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= pause {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
		content, err = fetch(ctx, route, query)
	}
	if err != nil {
		return err
	}
	return decode(hidden, route, content, out)
}

// Write sends body to a route, once. It reads the reply into out, unless out is nil.
//
// It waits for the answer also when the caller has gone, because Vikunja can finish a request that
// nobody listens to. Only the time limit of one request ends the wait: what Vikunja does after that
// can still overwrite a later write.
func (c *Call) Write(ctx context.Context, route Route, body, out any) error {
	if ctx.Err() != nil {
		c.write = NotSent
		return &Error{Kind: Timeout, Message: fmt.Sprintf("the call ended before %s was sent", route)}
	}
	c.write = MaybeMade // Until an answer says something else.
	content, err := c.request(context.WithoutCancel(ctx), route, nil, body)
	if err == nil && out == nil && len(content) > 0 {
		out = new(jsontext.Value) // A page of a proxy is no answer of Vikunja.
	}
	if err == nil && out != nil {
		err = decode(c.secrets, route, content, out)
	}
	failed, ok := errors.AsType[*Error](err)
	switch {
	case err == nil:
		c.write, c.wrote, c.inStep = NotSent, true, true
	case ok && failed.Unsure():
		failed.Message += ". The change may have been made; read before you try again"
	case ok && failed.Kind == Refused:
		c.write = Denied
	}
	return err
}

// decode reads the answer to a request into out. An error shows none of hidden.
func decode(hidden secrets, route Route, content []byte, out any) error {
	if err := json.Unmarshal(content, out); err != nil {
		// The error can quote the answer, also with escapes or cut off. When the answer repeats a secret,
		// or nothing can tell, the error comes from the answer without it.
		clean := without(hidden, content)
		if len(content) > 0 && clean == nil || bytes.Contains(clean, []byte(tokenMark)) {
			if err = json.Unmarshal(clean, out); err == nil || clean == nil {
				err = errors.New("it is not valid JSON")
			}
		}
		message := fmt.Sprintf("Vikunja answered %s with something that this server cannot read: %v", route, err)
		page := bytes.TrimSpace(bytes.TrimPrefix(content, []byte("\ufeff"))) // Without a byte order mark.
		if bytes.HasPrefix(page, []byte("<")) {                              // A web page: no JSON starts so.
			message += ". It is a web page, which can be the login page of a proxy in front of Vikunja. " + proxyHeaders + needsVikunja()
		}
		return &Error{Kind: Unreadable, Message: message}
	}
	return nil
}

func (c *Call) request(ctx context.Context, route Route, query url.Values, body any) ([]byte, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("encode the body of %s: %w", route, err)
		}
	}
	content, err := c.send(ctx, route, query, payload)
	if isUnauthorized(err) {
		return nil, c.explain(ctx, err, route, query)
	}
	return content, err
}

func isUnauthorized(err error) bool {
	var failed *Error
	return errors.As(err, &failed) && failed.Status == http.StatusUnauthorized
}

// refusesToken reports whether err is a 401 that Vikunja itself wrote.
func refusesToken(err error) bool {
	failed, ok := errors.AsType[*Error](err)
	return ok && failed.Status == http.StatusUnauthorized && !failed.Foreign
}

func (c *Call) send(ctx context.Context, route Route, query url.Values, payload []byte) ([]byte, error) {
	if ctx.Err() == nil { // Otherwise nothing leaves this host.
		c.sent.Add(1)
	}
	return c.client.do(ctx, "/api/v2", c.token, true, route, query, payload, &c.answered)
}

func (c *Client) do(ctx context.Context, prefix string, token Token, authenticated bool,
	route Route, query url.Values, payload []byte, answered *atomic.Pointer[time.Time],
) ([]byte, error) {
	limited, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	target := c.base + prefix + route.Path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(limited, route.Method, target, body)
	if err != nil {
		return nil, fmt.Errorf("prepare %s: %w", route, err)
	}
	for _, header := range c.headers {
		request.Header.Set(header.Name, header.Value)
	}
	if authenticated {
		request.Header.Set("Authorization", "Bearer "+token.Value)
	}
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		media := "application/json"
		if route.Method == http.MethodPatch {
			media = "application/merge-patch+json"
		}
		request.Header.Set("Content-Type", media)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, c.unreachable(ctx, token, route, err)
	}
	defer response.Body.Close() // Only read from: its error says nothing more than the read did.
	if answered != nil {
		if at, err := http.ParseTime(response.Header.Get("Date")); err == nil {
			answered.Store(&at)
		}
	}

	refused := response.StatusCode >= 300 && response.StatusCode != http.StatusNotModified
	limit := int64(maxBody)
	if refused {
		limit = maxErrorBody
	}
	content, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if refused { // Also when the rest of the answer got lost: the status says enough.
		if err != nil {
			content = nil // It can end inside of a repeated token.
		}
		if response.StatusCode < 400 {
			return nil, c.redirect(route, response, c.secrets(token))
		}
		return nil, refusal(route, response, without(c.secrets(token), content))
	}
	switch {
	case err != nil:
		return nil, c.unreachable(ctx, token, route, err)
	case int64(len(content)) > limit:
		return nil, &Error{Kind: TooLarge, Message: fmt.Sprintf("Vikunja answered %s with more than %d MiB", route, maxBody>>20)}
	}
	return content, nil
}

// tokenMark stands where an answer repeated the token or the value of a header.
const tokenMark = "[token]"

// without takes the secrets out of an answer: a proxy can repeat the request in its error page. JSON can
// write any letter as an escape, so it is first written again without them. Of a text with escapes
// that is no JSON, or not all of it, nothing is left.
func without(hidden secrets, content []byte) []byte {
	if len(hidden) == 0 {
		return content
	}
	plain := jsontext.Value(bytes.Clone(content))
	if plain.Format(jsontext.AllowInvalidUTF8(true), jsontext.AllowDuplicateNames(true)) == nil {
		content = plain
	} else if bytes.ContainsRune(content, '\\') {
		return nil
	}
	return hidden.hideIn(content)
}

func (c *Client) redirect(route Route, response *http.Response, hidden secrets) *Error {
	failed := &Error{Kind: Redirect, Status: response.StatusCode, Route: route, Location: response.Header.Get("Location")}
	where, remedy := "", "Set VIKUNJA_URL to the final address"
	if target, err := response.Location(); err == nil && target.Host != "" {
		where = " to " + shownAddress(target, hidden)
		if own, err := url.Parse(c.base); err == nil && !strings.EqualFold(own.Hostname(), target.Hostname()) {
			remedy += ". Another host can also be the login page of a proxy in front of Vikunja. " + proxyHeaders
		}
	}
	failed.Message = fmt.Sprintf("Vikunja answered %s with a redirect (HTTP %d)%s, which this server does not follow. %s",
		route, failed.Status, where, remedy)
	return failed
}

const maxShownAddress = 200

// shownAddress is scheme, host and path of an address. The rest can hold a login or a session.
func shownAddress(address *url.URL, hidden secrets) string {
	path := hidden.hide(address.Path)
	for range 3 { // An address inside of an address is escaped once more, and so is a secret in it.
		if plain, err := url.PathUnescape(path); err == nil {
			path = hidden.hide(plain) // At once: the next step or the cut below can change a secret.
		}
	}
	if at := strings.IndexAny(path, "?#"); at >= 0 { // The query of such an inner address.
		path = path[:at]
	}
	text := hidden.hide(address.Scheme + "://" + address.Host + path)
	text = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, text)
	if runes := []rune(text); len(runes) > maxShownAddress { // After hiding: a cut secret is not found.
		return string(runes[:maxShownAddress]) + "..."
	}
	return text
}

func refusal(route Route, response *http.Response, content []byte) *Error {
	status := response.StatusCode
	number, text, own := problem(content)
	failed := &Error{Kind: Refused, Status: status, Number: number, Route: route, Message: fmt.Sprintf(
		"Vikunja %s failed (HTTP %d): %s", route, status, text)}
	// A read of these paths names no object, and every supported Vikunja has them. A write can name a
	// missing one in its body, and a Vikunja error number shows that Vikunja handled the request.
	if status == http.StatusNotFound && number == 0 && route.Method == http.MethodGet &&
		slices.Contains([]string{ReadUser.Path, ListProjects.Path, ListTasks.Path, ListLabels.Path, ListTeams.Path,
			testToken.Path, infoRoute.Path}, route.Path) {
		failed.Message += needsVikunja()
	}
	// A gateway can repeat the status as its code. No code of Vikunja is one of the two.
	if (!own || number == status) && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
		failed.Foreign = true
		failed.Message += proxyRefused
	}
	if status == http.StatusTooManyRequests {
		// The header can also hold a date, or nothing.
		if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
			failed.pause = time.Duration(min(seconds, maxPause)) * time.Second
		}
	}
	return failed
}

func (c *Client) unreachable(ctx context.Context, token Token, route Route, err error) *Error {
	failed := &Error{Kind: Network}
	reason := err.Error()
	if wrapped, ok := errors.AsType[*url.Error](err); ok { // Its own text repeats the method and the address.
		reason = wrapped.Err.Error()
	}
	if strings.HasPrefix(reason, "failed to parse Location header") { // It quotes the query too, which can hold a login.
		reason = "it redirects to an address that cannot be read"
	}
	reason = c.secrets(token).hide(reason) // It can quote a broken header, and an answer can repeat the request.
	if errors.Is(err, context.DeadlineExceeded) {
		failed.Kind, reason = Timeout, "no answer in time"
		if ctx.Err() != nil {
			reason = "the call reached its deadline"
		}
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		reason += ". For a private certificate authority, set VIKUNJA_CA_FILE to a file with its certificate and restart the server"
	}
	failed.Message = fmt.Sprintf("Vikunja did not answer %s at %s: %s", route, c.base, reason)
	return failed
}

// ErrPermissionsNotShown says that Vikunja takes the token but does not say what the token may do.
// Vikunja 2.8.0 answers so.
var ErrPermissionsNotShown = errors.New("this version of Vikunja does not show the permissions of a token")

// TokenPermissions asks Vikunja, with one request, whether it accepts the token and returns the
// permissions held by it. The error ErrPermissionsNotShown is about a token that Vikunja takes.
func (c *Call) TokenPermissions(ctx context.Context) (map[string][]string, error) {
	content, err := c.send(ctx, testToken, nil, nil)
	if failed, ok := errors.AsType[*Error](err); ok && failed.Status == http.StatusUnauthorized {
		failed.Reason = TokenInvalid
		if failed.Foreign {
			failed.Reason = ReasonUnknown
		}
	}
	if err != nil {
		return nil, err
	}
	return heldPermissions(c.secrets, content)
}

// CheckToken asks Vikunja, with one request, whether it takes the token, whatever the permissions
// of the token are.
func (c *Call) CheckToken(ctx context.Context) error {
	_, err := c.TokenPermissions(ctx)
	if errors.Is(err, ErrPermissionsNotShown) {
		return nil
	}
	return err
}

// heldPermissions reads the reply about a valid token. The key "permissions", or the schema that
// Vikunja 2.8.0 names instead, shows that Vikunja wrote it: a page of a proxy or the answer of
// another service at a wrong address is no proof. The map under the key can be empty or null.
func heldPermissions(hidden secrets, content []byte) (map[string][]string, error) {
	var reply struct {
		Permissions jsontext.Value `json:"permissions"`
		Schema      jsontext.Value `json:"$schema"`
		Message     jsontext.Value `json:"message"`
	}
	if err := decode(hidden, testToken, content, &reply); err != nil {
		return nil, err
	}
	if reply.Permissions == nil && string(reply.Message) == `"ok"` &&
		strings.HasSuffix(string(reply.Schema), `/api/v2/schemas/TokenTestBodyBody.json"`) {
		return nil, ErrPermissionsNotShown
	}
	if reply.Permissions == nil {
		return nil, &Error{Kind: Unreadable, Message: fmt.Sprintf("Vikunja answered %s without the permissions of the token", testToken)}
	}
	var held map[string][]string
	err := decode(hidden, testToken, reply.Permissions, &held)
	return held, err
}

// explain says why a token was refused. Vikunja answers 401 to a token that is not valid and to one
// that lacks a permission, so the reason takes one more request.
func (c *Call) explain(ctx context.Context, cause error, route Route, query url.Values) error {
	var failed *Error
	if !errors.As(cause, &failed) {
		return cause
	}
	explained := *failed
	explained.Message = strings.TrimSuffix(explained.Message, proxyRefused) // The test of the token can show more.
	needed := strings.Join(route.permissions(query), " and ")
	content, err := c.send(ctx, testToken, nil, nil)
	var held map[string][]string
	if err == nil {
		held, err = heldPermissions(c.secrets, content)
	}
	switch {
	case refusesToken(err):
		explained.Reason = TokenInvalid
		explained.Message += fmt.Sprintf(". The API token %s is not valid: it is wrong, expired or disabled", c.token.Name)
	case err != nil && failed.Foreign:
		explained.Reason = ReasonUnknown
		explained.Message += proxyRefused + fmt.Sprintf(". Without such a proxy, the API token %s is not valid or lacks the permission %s",
			c.token.Name, needed)
	case err != nil:
		explained.Reason = ReasonUnknown
		explained.Message += fmt.Sprintf(". The API token %s is not valid or lacks the permission %s", c.token.Name, needed)
	default:
		missing := slices.DeleteFunc(route.permissions(query), func(one string) bool {
			group, name, _ := strings.Cut(one, ".")
			return slices.Contains(held[group], name)
		})
		if len(missing) == 0 && failed.Foreign { // Vikunja takes the token, so something else refused this request.
			explained.Reason = ReasonUnknown
			explained.Message += proxyRefused + fmt.Sprintf(". The API token %s is valid and has the permission %s", c.token.Name, needed)
			break
		}
		explained.Reason = PermissionMissing
		if len(missing) == 0 {
			missing = route.permissions(query)
		}
		explained.Message += fmt.Sprintf(". The API token %s is valid but lacks the permission %s. "+
			"The permissions of a token are fixed when it is created, so make a new one",
			c.token.Name, strings.Join(missing, " and "))
	}
	if explained.Reason == ReasonUnknown && failed.Foreign {
		explained.Message += ". The server reads its settings only at its start: restart the server after a change"
	} else {
		explained.Message += ". The server reads a token only at its start: restart the server after you replace it"
	}
	return &explained
}

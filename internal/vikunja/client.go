// Package vikunja is the connection to the Vikunja API, version 2.
//
// A Client lives as long as the server. Each tool call opens one Call, which writes with one token.
// The client connects directly: it follows no redirect and uses no proxy, so a token reaches the
// configured address and nothing else.
package vikunja

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	maxBody      = 5 << 20
	maxErrorBody = 64 << 10
	retryPause   = 250 * time.Millisecond
)

// Client is what the calls of one server share.
type Client struct {
	base    string
	timeout time.Duration
	http    *http.Client
}

// NewClient returns a client for the Vikunja at base. One request takes at most timeout.
func NewClient(base string, timeout time.Duration) *Client {
	return &Client{
		base:    base,
		timeout: timeout,
		http: &http.Client{
			Transport: &http.Transport{
				TLSHandshakeTimeout: timeout,
				IdleConnTimeout:     90 * time.Second,
				MaxIdleConnsPerHost: 4,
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
	client *Client
	// token returns the current token. It is asked again after Vikunja refused the last one.
	token func() (Token, error)
}

func (c *Client) Call(token func() (Token, error)) *Call { return &Call{client: c, token: token} }

// Get reads a route into out. Rich text comes as Markdown.
func (c *Call) Get(ctx context.Context, route Route, query url.Values, out any) error {
	asked := url.Values{"format": {"markdown"}}
	maps.Copy(asked, query)
	return c.read(ctx, route, asked, out)
}

// GetStored reads a route into out, with rich text as the HTML that Vikunja stores.
func (c *Call) GetStored(ctx context.Context, route Route, out any) error {
	return c.read(ctx, route, nil, out)
}

func (c *Call) read(ctx context.Context, route Route, query url.Values, out any) error {
	content, err := c.request(ctx, route, query, nil)
	var failed *Error
	if errors.As(err, &failed) && failed.transient() {
		select {
		case <-ctx.Done():
			return err
		case <-time.After(retryPause):
		}
		content, err = c.request(ctx, route, query, nil)
	}
	if err != nil {
		return err
	}
	return decode(route, content, out)
}

// Write sends body to a route, once. It reads the reply into out, unless out is nil.
//
// It waits for the answer also when the caller has gone, because Vikunja can finish a request that
// nobody listens to. Only the time limit of one request ends the wait: what Vikunja does after that
// can still overwrite a later write.
func (c *Call) Write(ctx context.Context, route Route, body, out any) error {
	if ctx.Err() != nil {
		return &Error{Kind: Timeout, Message: fmt.Sprintf("the call ended before %s was sent", route)}
	}
	content, err := c.request(context.WithoutCancel(ctx), route, nil, body)
	if err == nil && out == nil && len(content) > 0 {
		out = new(jsontext.Value) // A page of a proxy is no answer of Vikunja.
	}
	if err == nil && out != nil {
		err = decode(route, content, out)
	}
	if failed, ok := errors.AsType[*Error](err); ok && failed.Unsure() {
		failed.Message += ". The change may have been made; read before you try again"
	}
	return err
}

func decode(route Route, content []byte, out any) error {
	if err := json.Unmarshal(content, out); err != nil {
		return &Error{
			Kind:    Unreadable,
			Message: fmt.Sprintf("Vikunja answered %s with something that this server cannot read: %v", route, err),
		}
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
	token, err := c.currentToken()
	if err != nil {
		return nil, err
	}
	content, err := c.send(ctx, route, query, payload, token)
	if !isUnauthorized(err) {
		return content, err
	}
	// Vikunja does nothing for a token that it refuses, so a write may be sent again too.
	if token, err = c.currentToken(); err != nil {
		return nil, err
	}
	content, err = c.send(ctx, route, query, payload, token)
	if isUnauthorized(err) {
		return nil, c.explain(ctx, err, route, query, token)
	}
	return content, err
}

func (c *Call) currentToken() (Token, error) {
	token, err := c.token()
	if err != nil {
		return Token{}, &Error{Kind: NoToken, Message: err.Error()}
	}
	return token, nil
}

func isUnauthorized(err error) bool {
	var failed *Error
	return errors.As(err, &failed) && failed.Status == http.StatusUnauthorized
}

func (c *Call) send(ctx context.Context, route Route, query url.Values, payload []byte, token Token) ([]byte, error) {
	limited, cancel := context.WithTimeout(ctx, c.client.timeout)
	defer cancel()
	target := c.client.base + "/api/v2" + route.Path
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
	request.Header.Set("Authorization", "Bearer "+token.Value)
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		media := "application/json"
		if route.Method == http.MethodPatch {
			media = "application/merge-patch+json"
		}
		request.Header.Set("Content-Type", media)
	}
	response, err := c.client.http.Do(request)
	if err != nil {
		return nil, c.unreachable(ctx, route, err)
	}
	defer response.Body.Close() // Only read from: its error says nothing more than the read did.

	refused := response.StatusCode >= 300 && response.StatusCode != http.StatusNotModified
	limit := int64(maxBody)
	if refused {
		limit = maxErrorBody
	}
	content, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	switch {
	case err != nil:
		return nil, c.unreachable(ctx, route, err)
	case refused:
		return nil, refusal(route, response.StatusCode, content)
	case int64(len(content)) > limit:
		return nil, &Error{Kind: TooLarge, Message: fmt.Sprintf("Vikunja answered %s with more than %d MiB", route, maxBody>>20)}
	}
	return content, nil
}

func refusal(route Route, status int, content []byte) *Error {
	if status < 400 {
		return &Error{Kind: Redirect, Status: status, Message: fmt.Sprintf(
			"Vikunja answered %s with a redirect (HTTP %d), which this server does not follow. "+
				"Set VIKUNJA_URL to the final address", route, status)}
	}
	number, text := problem(content)
	return &Error{Kind: Refused, Status: status, Number: number, Message: fmt.Sprintf(
		"Vikunja %s failed (HTTP %d): %s", route, status, text)}
}

func (c *Call) unreachable(ctx context.Context, route Route, err error) *Error {
	failed := &Error{Kind: Network}
	reason := err.Error()
	if wrapped, ok := errors.AsType[*url.Error](err); ok { // Its own text repeats the method and the address.
		reason = wrapped.Err.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		failed.Kind, reason = Timeout, "no answer in time"
		if ctx.Err() != nil {
			reason = "the call reached its deadline"
		}
	}
	failed.Message = fmt.Sprintf("Vikunja did not answer %s at %s: %s", route, c.client.base, reason)
	return failed
}

// explain says why a token was refused. Vikunja answers 401 to a token that is not valid and to one
// that lacks a permission, so the reason takes one more request.
func (c *Call) explain(ctx context.Context, cause error, route Route, query url.Values, token Token) error {
	var failed *Error
	if !errors.As(cause, &failed) {
		return cause
	}
	explained := *failed
	content, err := c.send(ctx, testToken, nil, nil, token)
	var held struct {
		Permissions map[string][]string `json:"permissions"`
	}
	switch {
	case isUnauthorized(err):
		explained.Message += fmt.Sprintf(". The API token %s is not valid: it is wrong, expired or disabled", token.Name)
	case err != nil || json.Unmarshal(content, &held) != nil:
		explained.Message += fmt.Sprintf(". The API token %s is not valid or lacks the permission %s",
			token.Name, strings.Join(route.permissions(query), " and "))
	default:
		missing := slices.DeleteFunc(route.permissions(query), func(one string) bool {
			group, name, _ := strings.Cut(one, ".")
			return slices.Contains(held.Permissions[group], name)
		})
		if len(missing) == 0 {
			missing = route.permissions(query)
		}
		explained.Message += fmt.Sprintf(". The API token %s is valid but lacks the permission %s. "+
			"The permissions of a token are fixed when it is created, so make a new one",
			token.Name, strings.Join(missing, " and "))
	}
	return &explained
}

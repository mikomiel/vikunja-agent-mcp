package vikunja

import (
	"bytes"
	"cmp"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Header is one header that every request to Vikunja carries, for a proxy in front of it. Its value
// can be a secret.
type Header struct {
	Name  string
	Value string
}

// minSecret is the length from which the value of a header is hidden. A shorter one keeps nothing
// secret, and hiding it would tear numbers and words out of every message.
const minSecret = 4

var escape = regexp.MustCompile(`%[0-9A-F]{2}`)

// Forms returns the ways in which a text can repeat the value of the header, or nothing when the
// value is too short to be a secret.
func (h Header) Forms() []string {
	if len(h.Value) < minSecret {
		return nil
	}
	quoted := strconv.Quote(h.Value)
	forms := []string{
		h.Value, quoted[1 : len(quoted)-1], html.EscapeString(h.Value), url.QueryEscape(h.Value), url.PathEscape(h.Value),
	}
	for _, form := range forms[3:] { // Some servers escape with small letters.
		forms = append(forms, escape.ReplaceAllStringFunc(form, strings.ToLower))
	}
	slices.Sort(forms)
	return slices.Compact(forms)
}

// secrets is the texts that no message may show, the longest first: one can hold another.
type secrets []string

// secrets returns what the requests with token carry.
func (c *Client) secrets(token Token) secrets {
	var all secrets
	if token.Value != "" { // ReplaceAll would find it between any two letters.
		all = append(all, token.Value)
	}
	for _, header := range c.headers {
		all = append(all, header.Forms()...)
	}
	slices.SortFunc(all, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return all
}

func (s secrets) hide(text string) string {
	for _, one := range s {
		text = strings.ReplaceAll(text, one, tokenMark)
	}
	return text
}

func (s secrets) hideIn(content []byte) []byte {
	for _, one := range s {
		content = bytes.ReplaceAll(content, []byte(one), []byte(tokenMark))
	}
	return content
}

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

// minPart is the same for a part of a value. It is longer, because a part can be a plain word.
const minPart = 8

var escape = regexp.MustCompile(`%[0-9A-F]{2}`)

// Forms returns the ways in which a text can repeat the value of the header, or nothing when the
// value is too short to be a secret.
func (h Header) Forms() []string {
	if len(h.Value) < minSecret {
		return nil
	}
	var forms []string
	for _, one := range append(parts(h.Value), h.Value) {
		quoted := strconv.Quote(one)
		query := url.QueryEscape(one)
		forms = append(forms, one, quoted[1:len(quoted)-1], html.EscapeString(one))
		for _, form := range []string{query, strings.ReplaceAll(query, "%2F", "/"), url.PathEscape(one)} {
			forms = append(forms, form, escape.ReplaceAllStringFunc(form, strings.ToLower)) // Some servers escape with small letters.
		}
	}
	slices.Sort(forms)
	return slices.Compact(forms)
}

// parts returns what a proxy can repeat of a value without the rest: the login after its scheme, as
// in "Bearer ...", and the value of each cookie.
func parts(value string) []string {
	var found []string
	for one := range strings.SplitSeq(value, ";") {
		one = strings.TrimSpace(one)
		_, login, _ := strings.Cut(one, " ")
		_, cookie, _ := strings.Cut(one, "=")
		for _, part := range []string{login, cookie} {
			if part = strings.Trim(part, ` "`); len(part) >= minPart { // A value can be in quotes.
				found = append(found, part)
			}
		}
	}
	return found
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

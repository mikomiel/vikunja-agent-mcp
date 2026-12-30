package richtext

import (
	"html"
	"strings"

	xhtml "golang.org/x/net/html"
)

const actorPrefix = "Actor: "

// WithActor appends one attribution paragraph naming actor to newHTML unless newHTML already
// contains a top-level actor attribution paragraph. When previousHTML already contains one,
// that earlier actor is preserved so edits remain idempotent even across different actors.
func WithActor(newHTML, previousHTML, actor string) string {
	if strings.TrimSpace(newHTML) == "" || len(newHTML) > maxHTML {
		return newHTML
	}
	if findActor(parse(newHTML)) != "" {
		return newHTML
	}
	chosen := ""
	if previousHTML != "" && len(previousHTML) <= maxHTML {
		chosen = findActor(parse(previousHTML))
	}
	if chosen == "" {
		chosen = cleanActor(actor)
	}
	if chosen == "" {
		return newHTML
	}
	return newHTML + "<p>" + actorPrefix + html.EscapeString(chosen) + "</p>"
}

// StripActor removes top-level actor attribution paragraphs from stored HTML so duplicate
// matching ignores actor names.
func StripActor(document string) string {
	if document == "" || len(document) > maxHTML || !strings.Contains(document, "Actor") {
		return document
	}
	body := parse(document)
	var remove []*xhtml.Node
	for child := range body.ChildNodes() {
		if actorFromParagraph(child) != "" {
			remove = append(remove, child)
		}
	}
	if len(remove) == 0 {
		return document
	}
	for _, node := range remove {
		body.RemoveChild(node)
	}
	var b strings.Builder
	for child := range body.ChildNodes() {
		if err := xhtml.Render(&b, child); err != nil {
			return document
		}
	}
	return b.String()
}

func cleanActor(actor string) string {
	return strings.Join(strings.Fields(actor), " ")
}

func findActor(body *xhtml.Node) string {
	for child := range body.ChildNodes() {
		if actor := actorFromParagraph(child); actor != "" {
			return actor
		}
	}
	return ""
}

func actorFromParagraph(n *xhtml.Node) string {
	if n.Type != xhtml.ElementNode || n.Data != "p" {
		return ""
	}
	var b strings.Builder
	var walk func(*xhtml.Node) bool
	walk = func(cur *xhtml.Node) bool {
		switch cur.Type {
		case xhtml.TextNode:
			b.WriteString(cur.Data)
		case xhtml.CommentNode:
		case xhtml.ElementNode:
			switch cur.Data {
			case "em", "i", "strong", "b", "span", "u":
			default:
				return false
			}
		default:
			return false
		}
		for child := range cur.ChildNodes() {
			if !walk(child) {
				return false
			}
		}
		return true
	}
	for child := range n.ChildNodes() {
		if !walk(child) {
			return ""
		}
	}
	return actorText(b.String())
}

func actorText(text string) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, actorPrefix) || strings.ContainsAny(trimmed, "\r\n") {
		return ""
	}
	return cleanActor(strings.TrimPrefix(trimmed, actorPrefix))
}

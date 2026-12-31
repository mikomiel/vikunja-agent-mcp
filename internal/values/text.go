package values

import (
	"bytes"
	"errors"
	"unicode/utf8"
)

// FileText returns the text of a file without the byte order mark that some Windows editors put at
// its start. It refuses UTF-16, which PowerShell 5.1 writes by default: without a mark, only its NUL
// bytes give it away. An error never shows the content, which can be a token.
func FileText(content []byte) (string, error) {
	content = bytes.TrimPrefix(content, []byte("\ufeff"))
	if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		return "", errors.New("the file is not UTF-8 text: save it as UTF-8")
	}
	return string(content), nil
}

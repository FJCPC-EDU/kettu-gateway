package kettubridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// Decoder.Token still buffers an entire string. Validate strings as they pass,
// keeping only a short prefix for field names and the nonempty ID check. The
// original bytes in the temporary file are never rewritten.
type archiveReader struct {
	ctx    context.Context
	r      *bufio.Reader
	quoted bool
	length int
}

var errArchive = errors.New("invalid archive JSON")

func (a *archiveReader) Read(p []byte) (int, error) {
	// Never let the token decoder consume a partial buffer and miss its error.
	n := 0
	for n < len(p) {
		if a.r.Buffered() == 0 && a.ctx.Err() != nil {
			return 0, a.ctx.Err()
		}
		c, size, err := a.r.ReadRune()
		if err == io.EOF {
			return n, io.EOF
		}
		if err != nil {
			return 0, err
		}
		if c == '"' {
			a.quoted = !a.quoted
			a.length = 0
		} else if a.quoted {
			if c < ' ' || (c == utf8.RuneError && size == 1) {
				return 0, errArchive
			}
			if c == '\\' {
				esc, err := a.r.ReadByte()
				if err != nil {
					return 0, errArchive
				}
				switch esc {
				case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				case 'u':
					for range 4 {
						d, err := a.r.ReadByte()
						if err != nil || !(d >= '0' && d <= '9' || d >= 'a' && d <= 'f' || d >= 'A' && d <= 'F') {
							return 0, errArchive
						}
					}
				default:
					return 0, errArchive
				}
				c = '?'
			}
			if a.length >= 16 {
				continue
			}
			a.length++
			if c >= utf8.RuneSelf {
				c = '?'
			}
		} else {
			// Archive numbers are machine-sized. Bound malformed numeric tokens too.
			if c >= utf8.RuneSelf {
				return 0, errArchive
			}
			if (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '+' || c == 'e' || c == 'E' {
				a.length++
				if a.length > 128 {
					return 0, errArchive
				}
			} else {
				a.length = 0
			}
		}
		p[n] = byte(c)
		n++
	}
	return n, nil
}

func validArchive(ctx context.Context, r io.Reader) bool {
	d := json.NewDecoder(&archiveReader{ctx: ctx, r: bufio.NewReaderSize(r, 32<<10)})
	d.UseNumber()
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	var id, request, response bool
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return false
		}
		value, err := d.Token()
		if err != nil {
			return false
		}
		switch key {
		case "id":
			s, _ := value.(string)
			id = s != ""
		case "request":
			request = value == json.Delim('{')
		case "response":
			response = value == json.Delim('{')
		}
		for depth := 0; ; {
			switch value {
			case json.Delim('{'), json.Delim('['):
				depth++
			case json.Delim('}'), json.Delim(']'):
				depth--
			}
			if depth == 0 {
				break
			}
			if depth > 10000 {
				return false
			}
			value, err = d.Token()
			if err != nil {
				return false
			}
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return false
	}
	_, err := d.Token()
	return err == io.EOF && id && request && response
}

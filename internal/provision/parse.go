package provision

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// parseFile reads one file of a format into settings.
func parseFile(f models.Format, name string, data []byte) ([]Setting, []Note, error) {
	if looksBinary(data) {
		return nil, nil, fmt.Errorf("binary or encrypted file (not supported)")
	}
	if strings.EqualFold(name, "OS79XX.TXT") {
		return []Setting{{Key: "image", Value: strings.TrimSpace(string(data)), File: name, Line: 1}}, nil, nil
	}
	switch f {
	case models.FormatCisco, models.FormatAastra:
		return parseLines(name, data, ":", false)
	case models.FormatYealink, models.FormatVTech:
		st, notes, err := parseLines(name, data, "=", false)
		if f == models.FormatYealink && err == nil && !bytes.HasPrefix(bytes.TrimLeft(data, "\ufeff \t\r\n"), []byte("#!version:")) {
			notes = append(notes, Note{Level: "warn", File: name, Line: 1, Message: "missing the #!version:1.0.0.1 first line (Yealink phones ignore such a file)"})
		}
		return st, notes, err
	case models.FormatPanasonic:
		st, notes, err := parseLines(name, data, "=", true)
		first, _, _ := bytes.Cut(bytes.TrimLeft(data, "\ufeff"), []byte("\n"))
		if err == nil && !strings.Contains(strings.ToLower(string(first)), "panasonic sip phone standard format file") {
			notes = append(notes, Note{Level: "warn", File: name, Line: 1, Message: `missing the "# Panasonic SIP Phone Standard Format File #" first line (the phone rejects the file)`})
		}
		return st, notes, err
	case models.FormatSPA:
		return parseFlatXML(name, data, "")
	case models.FormatGrandstream:
		return parseFlatXML(name, data, "config")
	case models.FormatPolycom:
		return parseAttrXML(name, data)
	}
	return nil, nil, fmt.Errorf("format %q has no parser", f)
}

// looksBinary: NUL bytes or invalid UTF-8 near the start (encrypted .tuz, Grandstream
// legacy cfg<mac>, AES-encrypted Yealink files).
func looksBinary(data []byte) bool {
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return true
	}
	for len(head) > 0 {
		r, n := utf8.DecodeRune(head)
		if r == utf8.RuneError && n == 1 && len(head) > 3 {
			return true
		}
		head = head[n:]
	}
	return false
}

// parseLines reads "key: value" (sep ":") or "key = value" (sep "=") text. '#' and ';'
// start comment lines; values may be quoted.
func parseLines(name string, data []byte, sep string, needQuotes bool) ([]Setting, []Note, error) {
	var out []Setting
	var notes []Note
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || line[0] == '#' || line[0] == ';' || strings.HasPrefix(line, "//") {
			continue
		}
		k, v, ok := strings.Cut(line, sep)
		if !ok || strings.TrimSpace(k) == "" {
			notes = append(notes, Note{Level: "warn", File: name, Line: n, Message: fmt.Sprintf("not a setting (want key %s value): %q", sep, clip(line))})
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if q, ok := unquote(v); ok {
			v = q
		} else {
			if needQuotes && v != "" {
				notes = append(notes, Note{Level: "warn", File: name, Line: n, Key: k, Message: "value is not in double quotes"})
			}
			// An unquoted value may end in a comment.
			if i := strings.Index(v, " #"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
		}
		out = append(out, Setting{Key: k, Value: v, File: name, Line: n})
	}
	if err := sc.Err(); err != nil {
		return out, notes, err
	}
	return out, notes, nil
}

func unquote(v string) (string, bool) {
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		return v[1 : len(v)-1], true
	}
	return v, false
}

func clip(s string) string {
	if len(s) > 60 {
		return s[:57] + "…"
	}
	return s
}

// lineOf finds the 1-based line of a byte offset.
func lineOf(data []byte, off int64) int {
	if off > int64(len(data)) {
		off = int64(len(data))
	}
	return bytes.Count(data[:off], []byte("\n")) + 1
}

// parseFlatXML reads elements with text as settings (SPA <Proxy_1_>host</Proxy_1_>,
// Grandstream <P47>host</P47>). With under set, only children of that element count.
func parseFlatXML(name string, data []byte, under string) ([]Setting, []Note, error) {
	dec := newDecoder(data)
	var out []Setting
	var notes []Note
	var stack []string
	var text strings.Builder
	inside := under == ""
	for {
		off := dec.InputOffset()
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return out, notes, fmt.Errorf("XML: %v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			text.Reset()
			if under != "" && strings.EqualFold(t.Name.Local, under) {
				inside = true
			}
			_ = off
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			depth := len(stack)
			stack = stack[:max(0, depth-1)]
			if under != "" && strings.EqualFold(t.Name.Local, under) {
				inside = false
				continue
			}
			// Leaf elements below the root (and below `under`).
			minDepth := 2
			if under != "" {
				minDepth = 3
			}
			if inside && depth >= minDepth {
				out = append(out, Setting{Key: t.Name.Local, Value: strings.TrimSpace(text.String()), File: name, Line: lineOf(data, dec.InputOffset())})
			}
			text.Reset()
		}
	}
	if len(out) == 0 {
		notes = append(notes, Note{Level: "warn", File: name, Message: "no settings found in the XML"})
	}
	return out, notes, nil
}

// parseAttrXML reads every attribute of every element as a setting (Polycom:
// <reg reg.1.address="1001" …/>).
func parseAttrXML(name string, data []byte) ([]Setting, []Note, error) {
	dec := newDecoder(data)
	var out []Setting
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return out, nil, fmt.Errorf("XML: %v", err)
		}
		if t, ok := tok.(xml.StartElement); ok {
			ln := lineOf(data, dec.InputOffset())
			for _, a := range t.Attr {
				out = append(out, Setting{Key: a.Name.Local, Value: a.Value, File: name, Line: ln})
			}
		}
	}
	var notes []Note
	if len(out) == 0 {
		notes = append(notes, Note{Level: "warn", File: name, Message: "no settings found in the XML"})
	}
	return out, notes, nil
}

func newDecoder(data []byte) *xml.Decoder {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	dec.CharsetReader = func(charset string, in io.Reader) (io.Reader, error) {
		switch strings.ToLower(charset) {
		case "iso-8859-1", "latin1", "latin-1", "us-ascii", "ascii", "windows-1252":
			b, err := io.ReadAll(in)
			if err != nil {
				return nil, err
			}
			r := make([]rune, len(b))
			for i, c := range b {
				r[i] = rune(c)
			}
			return strings.NewReader(string(r)), nil
		}
		return nil, fmt.Errorf("unsupported charset %q", charset)
	}
	return dec
}

// Package runlog keeps what agents may need to read again: whole tool results,
// and the text of run events.
package runlog

import (
	"context"
	"errors"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode/utf8"
)

const (
	MaxPageLines = 400
	MaxPageChars = 16_000
	MaxMatches   = 20
	MaxContext   = 5

	maxPattern  = 500
	clipChars   = 400
	clipContext = 200
	// maxSearchWork bounds text bytes times pattern size: RE2 takes time in
	// proportion to it, and a search that has started cannot be stopped.
	maxSearchWork = 1_000_000_000
)

var (
	ErrPosition = errors.New("there is no such line or character")
	ErrPattern  = errors.New("the pattern is not a valid RE2 expression of at most 500 bytes")
	ErrTooHeavy = errors.New("the pattern is too large for this much text: use a simpler one")
)

// Page is a part of a text. Pages read one after the other, each from the Next
// position of the one before, add up to the text byte for byte. Lines count
// from 1 and characters within a line from 0.
type Page struct {
	Text       string `json:"text"`
	Line       int    `json:"line"`
	Char       int    `json:"char"`
	NextLine   int    `json:"next_line,omitempty"`
	NextChar   int    `json:"next_char,omitempty"`
	EOF        bool   `json:"eof"`
	TotalLines int    `json:"total_lines"`
	TotalBytes int    `json:"total_bytes"`
}

// offset is where a character of a line starts.
func offset(s string, line, char int) (int, error) {
	if line < 1 || char < 0 {
		return 0, ErrPosition
	}
	at := 0
	for ; line > 1; line-- {
		i := strings.IndexByte(s[at:], '\n')
		if i < 0 {
			return 0, ErrPosition
		}
		at += i + 1
	}
	for ; char > 0; char-- {
		if at == len(s) || s[at] == '\n' {
			return 0, ErrPosition
		}
		_, n := utf8.DecodeRuneInString(s[at:])
		at += n
	}
	return at, nil
}

func countLines(s string) int {
	n := strings.Count(s, "\n")
	if s != "" && !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// ReadPage reads up to maxLines lines and MaxPageChars characters.
func ReadPage(s string, line, char, maxLines int) (Page, error) {
	if maxLines <= 0 || maxLines > MaxPageLines {
		maxLines = MaxPageLines
	}
	start, err := offset(s, line, char)
	if err != nil {
		return Page{}, err
	}
	p := Page{Line: line, Char: char, TotalLines: countLines(s), TotalBytes: len(s)}
	end, nextLine, nextChar := start, line, char
	for chars := 0; end < len(s) && chars < MaxPageChars && nextLine < line+maxLines; chars++ {
		_, n := utf8.DecodeRuneInString(s[end:])
		if s[end] == '\n' {
			nextLine, nextChar = nextLine+1, 0
		} else {
			nextChar++
		}
		end += n
	}
	p.Text = s[start:end]
	if p.EOF = end == len(s); !p.EOF {
		p.NextLine, p.NextChar = nextLine, nextChar
	}
	return p, nil
}

// Match is one place where a pattern occurs. Text is the line around it.
type Match struct {
	Line   int      `json:"line"`
	Char   int      `json:"char"`
	Text   string   `json:"text"`
	Before []string `json:"before,omitempty"`
	After  []string `json:"after,omitempty"`
}

// Pattern is a checked RE2 expression.
type Pattern struct {
	re   *regexp.Regexp
	size int
}

func Compile(expr string) (Pattern, error) {
	if expr == "" || len(expr) > maxPattern {
		return Pattern{}, ErrPattern
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return Pattern{}, ErrPattern
	}
	size := 1
	if _, whole := re.LiteralPrefix(); !whole {
		parsed, err := syntax.Parse(expr, syntax.Perl)
		if err != nil {
			return Pattern{}, ErrPattern
		}
		prog, err := syntax.Compile(parsed.Simplify())
		if err != nil {
			return Pattern{}, ErrPattern
		}
		size = len(prog.Inst)
	}
	return Pattern{re: re, size: size}, nil
}

// Search finds at most limit matches from a line on. Each line is searched by
// itself. more says that there is at least one further match.
func Search(ctx context.Context, s string, p Pattern, fromLine, around, limit int) (out []Match, more bool, err error) {
	if len(s) > maxSearchWork/p.size {
		return nil, false, ErrTooHeavy
	}
	around = min(max(around, 0), MaxContext)
	at, err := offset(s, max(fromLine, 1), 0)
	if err != nil {
		return nil, false, err
	}
	for no := max(fromLine, 1); at < len(s); no++ {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		end := len(s)
		if i := strings.IndexByte(s[at:], '\n'); i >= 0 {
			end = at + i
		}
		line := s[at:end]
		for _, loc := range p.re.FindAllStringIndex(line, limit-len(out)+1) {
			if len(out) == limit {
				return out, true, nil
			}
			out = append(out, Match{Line: no, Char: utf8.RuneCountInString(line[:loc[0]]), Text: clipAround(line, loc[0]),
				Before: linesBefore(s, at, around), After: linesAfter(s, end, around)})
		}
		at = end + 1
	}
	return out, false, nil
}

func linesBefore(s string, at, n int) []string {
	var out []string
	for ; n > 0 && at > 0; n-- {
		start := strings.LastIndexByte(s[:at-1], '\n') + 1
		out = append([]string{clipAround(s[start:at-1], 0)}, out...)
		at = start
	}
	return out
}

func linesAfter(s string, end, n int) []string {
	var out []string
	for ; n > 0 && end+1 < len(s); n-- {
		rest := s[end+1:]
		if i := strings.IndexByte(rest, '\n'); i >= 0 {
			rest = rest[:i]
		}
		out = append(out, clipAround(rest, 0))
		end += 1 + len(rest)
	}
	return out
}

// clipAround keeps about clipChars characters of a line around a position.
func clipAround(line string, at int) string {
	start, end := at, at
	for n := 0; n < clipContext/2 && start > 0; n++ {
		_, w := utf8.DecodeLastRuneInString(line[:start])
		start -= w
	}
	for n := 0; n < clipChars-clipContext/2 && end < len(line); n++ {
		_, w := utf8.DecodeRuneInString(line[end:])
		end += w
	}
	out := line[start:end]
	if start > 0 {
		out = "…" + out
	}
	if end < len(line) {
		out += "…"
	}
	return out
}

const (
	headLines, headChars = 20, 1200
	tailLines            = 5
)

// Preview is the start and the end of a text that is too long to give whole.
func Preview(s string) (head, tail string) {
	end := 0
	for lines, chars := 0, 0; end < len(s) && lines < headLines && chars < headChars; chars++ {
		if s[end] == '\n' {
			lines++
		}
		_, n := utf8.DecodeRuneInString(s[end:])
		end += n
	}
	start := len(s)
	for lines, chars := 0, 0; start > end && chars < headChars; chars++ {
		if s[start-1] == '\n' && start < len(s) {
			if lines++; lines == tailLines {
				break
			}
		}
		_, n := utf8.DecodeLastRuneInString(s[:start])
		start -= n
	}
	return s[:end], s[start:]
}

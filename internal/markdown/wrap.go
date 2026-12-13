package markdown

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark/v2/ast"
)

// Wrap reflows the paragraphs of a markdown source so no line runs past width
// runes where a break is possible, joining short lines as well as splitting
// long ones. It is the third entry point beside Render and PlainText and
// parses with the same parser, so it sees the same paragraphs the renderer
// does: headings, code blocks, tables and HTML blocks are never touched, and
// list markers and blockquote prefixes are kept, with continuation lines
// indented to match.
//
// Inside a paragraph a line break renders as a space, so wrapping only ever
// changes the source. Wrap enforces that rather than trusting its own
// tokenizer: if the result would render differently from the input, it
// returns the input unchanged and ok=false. CRLF line endings (which is what a
// browser submits from a textarea) are normalized to LF in both cases, so
// compare out against the normalized input to tell "already fits" apart.
func Wrap(src string, width int) (out string, ok bool) {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	source := []byte(src)
	doc := mdParser.Parse(source)

	type edit struct {
		start, end int
		text       string
	}
	var edits []edit
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		p, isPara := n.(*ast.Paragraph)
		if !entering || !isPara {
			return ast.WalkContinue, nil
		}
		segs := p.Source()
		if len(segs) == 0 {
			return ast.WalkSkipChildren, nil
		}
		for _, s := range segs {
			if s.Padding != 0 {
				// Tab-expanded indentation: the segment does not map
				// cleanly back to source columns, so leave it alone.
				return ast.WalkSkipChildren, nil
			}
		}
		start := lineStart(src, segs[0].Start)
		end := lineEnd(src, segs[len(segs)-1].Start)
		lines := make([]string, len(segs))
		for i, s := range segs {
			lines[i] = src[s.Start:lineEnd(src, s.Start)]
		}
		first := src[start:segs[0].Start]
		text := fillParagraph(lines, first, continuationPrefix(first), width)
		if src[start:end] != text {
			edits = append(edits, edit{start, end, text})
		}
		return ast.WalkSkipChildren, nil
	})

	// Walk visits in document order; apply back to front so earlier offsets
	// stay valid, skipping anything that would overlap (never expected, since
	// a paragraph owns whole lines, but cheap to rule out).
	out = src
	limit := len(src) + 1
	for i := len(edits) - 1; i >= 0; i-- {
		e := edits[i]
		if e.end >= limit {
			continue
		}
		out = out[:e.start] + e.text + out[e.end:]
		limit = e.start
	}
	if out != src && !sameRendering(src, out) {
		return src, false
	}
	return out, true
}

// sameRendering reports whether two sources render to the same HTML once
// whitespace runs are collapsed. Wrapping never touches a <pre>, so the only
// whitespace it can change is where HTML collapses whitespace anyway.
func sameRendering(a, b string) bool {
	norm := func(s string) string { return strings.Join(strings.Fields(string(Render(s))), " ") }
	return norm(a) == norm(b)
}

func lineStart(s string, pos int) int {
	return strings.LastIndexByte(s[:pos], '\n') + 1
}

func lineEnd(s string, pos int) int {
	if i := strings.IndexByte(s[pos:], '\n'); i >= 0 {
		return pos + i
	}
	return len(s)
}

// continuationPrefix turns a paragraph's first-line container prefix ("- ",
// "> 1. ") into the one its later lines need: blockquote markers stay, list
// markers become the equal-width indent CommonMark requires.
func continuationPrefix(first string) string {
	b := []byte(first)
	for i, c := range b {
		if c != '>' && c != ' ' {
			b[i] = ' '
		}
	}
	return string(b)
}

// fillParagraph refills one paragraph's lines. Hard line breaks (a trailing
// backslash or two trailing spaces) split it into groups that are filled
// independently, each still ending in its break.
func fillParagraph(lines []string, first, cont string, width int) string {
	var out []string
	var group []string
	prefix := first
	flush := func(hardSpaces bool) {
		units := breakUnits(strings.Join(group, "\n"))
		filled := fill(units, prefix, cont, width)
		if hardSpaces && len(filled) > 0 {
			filled[len(filled)-1] += "  "
		}
		out = append(out, filled...)
		group = group[:0]
		prefix = cont
	}
	for i, l := range lines {
		group = append(group, l)
		if i == len(lines)-1 {
			// A break at the very end of a paragraph is not a break.
			flush(false)
			break
		}
		trimmed := strings.TrimRight(l, " \t")
		switch {
		case trailingBackslashes(trimmed)%2 == 1 && trimmed == l:
			flush(false) // the backslash stays on its unit
		case len(l)-len(strings.TrimRight(l, " ")) >= 2:
			flush(true)
		}
	}
	return strings.Join(out, "\n")
}

func trailingBackslashes(s string) int {
	n := 0
	for n < len(s) && s[len(s)-1-n] == '\\' {
		n++
	}
	return n
}

// fill lays units out greedily: the first line carries prefix, every later
// one cont. A unit wider than the line gets a line of its own.
func fill(units []string, prefix, cont string, width int) []string {
	if len(units) == 0 {
		return []string{strings.TrimRight(prefix, " ")}
	}
	var lines []string
	cur := prefix + units[0]
	curLen := utf8.RuneCountInString(cur)
	for _, u := range units[1:] {
		uLen := utf8.RuneCountInString(u)
		if curLen+1+uLen > width {
			lines = append(lines, cur)
			cur = cont + u
			curLen = utf8.RuneCountInString(cont) + uLen
			continue
		}
		cur += " " + u
		curLen += 1 + uLen
	}
	return append(lines, cur)
}

// breakUnits splits paragraph text into the pieces a line may break between.
// A code span is one piece (its inner spacing is kept, newlines become
// spaces), and a word that would open a block if it began a line — a list
// marker, "#", ">", a fence, a setext or table underline — is glued to the
// word before it, so wrapping can never turn prose into structure.
func breakUnits(text string) []string {
	units, closed := scanUnits(text)
	if !closed {
		// An unmatched backtick is literal text, not a code span opener.
		units = strings.Fields(text)
	}
	var merged []string
	for _, u := range units {
		if len(merged) > 0 && startsBlock(u) {
			merged[len(merged)-1] += " " + u
			continue
		}
		merged = append(merged, u)
	}
	return merged
}

// scanUnits splits on whitespace outside code spans. closed is false when a
// backtick run never found its matching closer.
func scanUnits(text string) (units []string, closed bool) {
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			units = append(units, cur.String())
			cur.Reset()
		}
	}
	open := 0 // length of the backtick run that opened the current code span
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == '`':
			j := i
			for j < len(text) && text[j] == '`' {
				j++
			}
			run := j - i
			if open == 0 {
				open = run
			} else if run == open {
				open = 0
			}
			cur.WriteString(text[i:j])
			i = j
		case open > 0:
			if c == '\n' {
				c = ' '
			}
			cur.WriteByte(c)
			i++
		case c == '\\' && i+1 < len(text) && text[i+1] != '\n':
			cur.WriteString(text[i : i+2])
			i += 2
		case c == ' ' || c == '\t' || c == '\n':
			flush()
			i++
		default:
			cur.WriteByte(c)
			i++
		}
	}
	flush()
	return units, open == 0
}

var (
	orderedMarker = regexp.MustCompile(`^\d{1,9}[.)]$`)
	atxMarker     = regexp.MustCompile(`^#{1,6}$`)
	ruleLine      = regexp.MustCompile(`^(=+|-+|\*{3,}|_{3,})$`)
	tableDelim    = regexp.MustCompile(`^[|:]*-[-|:]*$`)
)

// startsBlock reports whether a unit, placed at the start of a line, could
// interrupt the paragraph or turn it into something else.
func startsBlock(u string) bool {
	switch u {
	case "-", "+", "*":
		return true
	}
	return orderedMarker.MatchString(u) ||
		atxMarker.MatchString(u) ||
		ruleLine.MatchString(u) ||
		tableDelim.MatchString(u) ||
		strings.HasPrefix(u, ">") ||
		strings.HasPrefix(u, "<") ||
		strings.HasPrefix(u, "|") ||
		strings.HasPrefix(u, "```") ||
		strings.HasPrefix(u, "~~~")
}

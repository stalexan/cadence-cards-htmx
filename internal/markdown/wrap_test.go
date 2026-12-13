package markdown

import (
	"strings"
	"testing"
)

// Every case runs through the same three checks on top of its expected
// output: the rewrap must be accepted, must render identically to the input
// (the property the whole feature rests on — checked here independently of
// Wrap's own guard), and must be a fixed point, so pressing the button twice
// is harmless.
func TestWrap(t *testing.T) {
	cases := []struct {
		name  string
		width int
		src   string
		want  string
	}{
		{
			name:  "long line is filled",
			width: 20,
			src:   "the quick brown fox jumps over the lazy dog and keeps running",
			want:  "the quick brown fox\njumps over the lazy\ndog and keeps\nrunning",
		},
		{
			name:  "narrow lines are joined",
			width: 40,
			src:   "the quick\nbrown fox\njumps over\nthe lazy dog",
			want:  "the quick brown fox jumps over the lazy\ndog",
		},
		{
			name:  "paragraphs stay separate",
			width: 20,
			src:   "one two three four five six\n\nseven eight\nnine\n",
			want:  "one two three four\nfive six\n\nseven eight nine\n",
		},
		{
			name:  "bullet list gets a hanging indent",
			width: 20,
			src:   "- alpha beta gamma delta epsilon\n- zeta",
			want:  "- alpha beta gamma\n  delta epsilon\n- zeta",
		},
		{
			name:  "ordered list gets a hanging indent",
			width: 20,
			src:   "1. alpha beta gamma delta epsilon\n2. zeta",
			want:  "1. alpha beta gamma\n   delta epsilon\n2. zeta",
		},
		{
			name:  "blockquote keeps its marker",
			width: 20,
			src:   "> alpha beta gamma delta epsilon zeta",
			want:  "> alpha beta gamma\n> delta epsilon zeta",
		},
		{
			name:  "list inside a blockquote",
			width: 20,
			src:   "> - alpha beta gamma delta epsilon",
			want:  "> - alpha beta gamma\n>   delta epsilon",
		},
		{
			name:  "lazy continuation becomes explicit",
			width: 40,
			src:   "> alpha beta\ngamma delta",
			want:  "> alpha beta gamma delta",
		},
		{
			name:  "code, headings and tables are untouched",
			width: 10,
			src: "# a heading that is far too long\n\n" +
				"```\nfenced code that is far too long\n```\n\n" +
				"    indented code that is far too long\n\n" +
				"| col a | col b |\n|-------|-------|\n| one two three | four five six |\n",
			want: "# a heading that is far too long\n\n" +
				"```\nfenced code that is far too long\n```\n\n" +
				"    indented code that is far too long\n\n" +
				"| col a | col b |\n|-------|-------|\n| one two three | four five six |\n",
		},
		{
			name:  "backslash hard break is kept",
			width: 20,
			src:   "alpha beta\\\ngamma delta epsilon zeta eta",
			want:  "alpha beta\\\ngamma delta epsilon\nzeta eta",
		},
		{
			name:  "two-space hard break is kept",
			width: 20,
			src:   "alpha beta  \ngamma delta epsilon zeta eta",
			want:  "alpha beta  \ngamma delta epsilon\nzeta eta",
		},
		{
			name:  "trailing spaces at paragraph end are dropped",
			width: 20,
			src:   "alpha beta  ",
			want:  "alpha beta",
		},
		{
			name:  "code span is never split and keeps its spacing",
			width: 20,
			src:   "call `foo(a,  b, c)` now please",
			want:  "call `foo(a,  b, c)`\nnow please",
		},
		{
			name:  "unmatched backtick is plain text",
			width: 12,
			src:   "a ` b c d e f g h",
			want:  "a ` b c d e\nf g h",
		},
		{
			name:  "list marker never starts a line",
			width: 12,
			src:   "items here: - and + and * and 1. and 2) too",
			want:  "items\nhere: -\nand + and *\nand 1.\nand 2) too",
		},
		{
			name:  "heading, quote, rule and fence markers never start a line",
			width: 8,
			src:   "aaaaaa # bbbbbb > cccccc === dddddd --- eeeeee ``` ffffff",
			want:  "aaaaaa #\nbbbbbb >\ncccccc ===\ndddddd ---\neeeeee ```\nffffff",
		},
		{
			name:  "long URL sits alone",
			width: 20,
			src:   "see https://example.com/a/very/long/path/indeed for more",
			want:  "see\nhttps://example.com/a/very/long/path/indeed\nfor more",
		},
		{
			name:  "CRLF input",
			width: 20,
			src:   "alpha beta\r\ngamma\r\n\r\ndelta\r\n",
			want:  "alpha beta gamma\n\ndelta\n",
		},
		{
			name:  "empty",
			width: 20,
			src:   "",
			want:  "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := Wrap(c.src, c.width)
			if !ok {
				t.Fatalf("Wrap(%q) refused", c.src)
			}
			if got != c.want {
				t.Errorf("Wrap(%q, %d)\n got: %q\nwant: %q", c.src, c.width, got, c.want)
			}
			if !sameRendering(c.src, got) {
				t.Errorf("rendering changed:\n before: %s\n  after: %s", Render(c.src), Render(got))
			}
			again, ok := Wrap(got, c.width)
			if !ok || again != got {
				t.Errorf("not idempotent: second pass gave %q (ok=%v)", again, ok)
			}
		})
	}
}

// A real-sized note at the production width: every line that can break fits.
func TestWrapFitsWidth(t *testing.T) {
	src := strings.Repeat("Spaced repetition schedules a review just before you would forget. ", 12)
	got, ok := Wrap(src, 80)
	if !ok {
		t.Fatal("Wrap refused")
	}
	for _, line := range strings.Split(got, "\n") {
		if len(line) > 80 {
			t.Errorf("line of %d columns: %q", len(line), line)
		}
	}
}

// The guard is what makes Wrap safe against tokenizer gaps, so it must
// actually notice a change in rendering.
func TestSameRenderingDetectsStructureChange(t *testing.T) {
	if sameRendering("alpha - beta", "alpha\n- beta") {
		t.Error("a paragraph turned into a list was judged the same")
	}
	if !sameRendering("alpha beta", "alpha\nbeta") {
		t.Error("a soft break was judged different from a space")
	}
}

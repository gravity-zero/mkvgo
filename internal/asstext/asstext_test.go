package asstext

import "testing"

func TestBlock(t *testing.T) {
	cases := map[string]string{
		`5,0,Default,Bob,0,0,0,,{\i1}Hi{\i0}\Nthere\hnow`: "Hi\nthere now",
		`0,0,Default,,0,0,0,,plain`:                       "plain",
		`0,0,Default,,0,0,0,,{\an8}top`:                   "top",
		`0,0,Default,,0,0,0,,a, b {nested {x}} c `:        "a, b  c ",
		`malformed without enough fields`:                 "malformed without enough fields",
	}
	for in, want := range cases {
		if got := string(Block([]byte(in))); got != want {
			t.Errorf("Block(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestText(t *testing.T) {
	if got := Text(`{\b1}x{\b0}\ny\Nz\hw`); got != "x\ny\nz w" {
		t.Errorf("Text = %q", got)
	}
}

package mediavariant

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWidthsFixtureMatches(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "testdata", "mediavariant", "widths.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Version int    `json:"version"`
		Format  string `json:"format"`
		Widths  []int  `json:"widths"`
	}
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fx.Widths, Widths[:]) {
		t.Fatalf("widths.json %v != Widths %v (the SDK compares against this fixture: update both)", fx.Widths, Widths)
	}
	if fx.Format != FormatWebP {
		t.Fatalf("format %q", fx.Format)
	}
	for i := 1; i < len(Widths); i++ {
		if Widths[i] <= Widths[i-1] {
			t.Fatal("Widths must be strictly increasing")
		}
	}
}

func TestParseQuery(t *testing.T) {
	type tc struct {
		name   string
		q      string
		active bool
		want   Params
		err    error
	}
	ok := func(w int) Params { return Params{Width: w, Format: "webp"} }
	al := func(w int) Params { return Params{Width: w, Format: "webp", Alias: true} }
	cases := []tc{
		{"empty", "", false, Params{}, nil},
		{"unrelated", "v=3&x=1", false, Params{}, nil},
		{"height alone ignored", "height=96", false, Params{}, nil},
		{"substring w= in other key", "show=1", false, Params{}, nil},
		{"canonical", "w=480&fm=webp", true, ok(480), nil},
		{"canonical order", "fm=webp&w=64", true, ok(64), nil},
		{"every width", "w=1600&fm=webp", true, ok(1600), nil},
		{"w=0", "w=0&fm=webp", true, Params{}, ErrBadWidth},
		{"w=-1", "w=-1&fm=webp", true, Params{}, ErrBadWidth},
		{"w=99999", "w=99999&fm=webp", true, Params{}, ErrWidthNotListed},
		{"w=1000000", "w=1000000&fm=webp", true, Params{}, ErrBadWidth},
		{"w=480abc", "w=480abc&fm=webp", true, Params{}, ErrBadWidth},
		{"w=+480", "w=%2B480&fm=webp", true, Params{}, ErrBadWidth},
		{"w=0480", "w=0480&fm=webp", true, ok(480), nil},
		{"not listed", "w=100&fm=webp", true, Params{}, ErrWidthNotListed},
		{"repeated w", "w=480&w=96&fm=webp", true, Params{}, ErrRepeatedParam},
		{"repeated fm", "w=480&fm=webp&fm=webp", true, Params{}, ErrRepeatedParam},
		{"fm=svg", "w=480&fm=svg", true, Params{}, ErrBadFormat},
		{"fm=avif not yet", "w=480&fm=avif", true, Params{}, ErrBadFormat},
		{"fm uppercase", "w=480&fm=WEBP", true, Params{}, ErrBadFormat},
		{"w without fm", "w=480", true, Params{}, ErrMissingParam},
		{"fm without w", "fm=webp", true, Params{}, ErrMissingParam},
		{"extra param", "w=480&fm=webp&q=90", true, Params{}, ErrExtraParam},
		{"canonical + alias mixed", "w=480&fm=webp&width=96", true, Params{}, ErrExtraParam},
		{"bad escape", "w=%zz&fm=webp", true, Params{}, ErrBadQuery},
		{"alias exact", "width=480", true, al(480), nil},
		{"alias rounds up", "width=97", true, al(128), nil},
		{"alias 1", "width=1", true, al(64), nil},
		{"alias with height", "width=96&height=96", true, al(96), nil},
		{"alias above max clamps", "width=99999", true, al(1600), nil},
		{"alias zero is lenient", "width=0", false, Params{}, nil},
		{"alias junk is lenient", "width=abc", false, Params{}, nil},
		{"alias bad height is lenient", "width=96&height=x", false, Params{}, nil},
		{"alias extra is lenient", "width=96&q=1", false, Params{}, nil},
		{"alias cache buster is lenient", "width=480&height=480&v=2", false, Params{}, nil},
		{"alias quality and fit are lenient", "width=480&quality=80&fit=cover", false, Params{}, nil},
		{"alias repeated is lenient", "width=96&width=128", false, Params{}, nil},
		{"alias with unrelated bad escape", "width=96&x=%zz", true, al(96), nil},
		{"alias long query is lenient", "width=96&pad=" + strings.Repeat("a", 4000), false, Params{}, nil},
		{"alias + fm", "width=96&fm=webp", true, Params{}, ErrExtraParam},
		{"huge junk without variant keys", strings.Repeat("a=b&", 3000), false, Params{}, nil},
		{"query of 8 KB with w", "w=480&fm=webp&x=" + strings.Repeat("a", 8192), true, Params{}, ErrQueryTooLong},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, active, err := ParseQuery(c.q)
			if active != c.active {
				t.Fatalf("active=%v want %v (err %v)", active, c.active, err)
			}
			if !errors.Is(err, c.err) {
				t.Fatalf("err=%v want %v", err, c.err)
			}
			if err == nil && got != c.want {
				t.Fatalf("got %+v want %+v", got, c.want)
			}
		})
	}
}

func TestRoundUpWidth(t *testing.T) {
	for _, w := range Widths {
		if RoundUpWidth(w) != w || RoundUpWidth(w-1) != w {
			t.Fatalf("round-up of %d", w)
		}
	}
	if RoundUpWidth(5000) != 1600 {
		t.Fatal("clamp")
	}
}

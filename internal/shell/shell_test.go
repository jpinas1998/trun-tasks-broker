package shell

import (
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestSegments(t *testing.T) {
	for src, want := range map[string][][]string{
		`a b && c "d e" | f`:           {{"a", "b"}, {"c", "d e"}, {"f"}},
		`a 2>&1 >out.txt <in b`:        {{"a", "b"}},
		`a &>x; b &>>y & c`:            {{"a"}, {"b"}, {"c"}},
		`x "$(y 'z|w')" $((1|2)) ${v}`: {{"y", "z|w"}, {"x", "$()", "$((1|2))", "${v}"}},
		`diff <(a) <(b)`:               {{"a"}, {"b"}, {"diff"}},
		"a <<X b\nc\nX\nd":             {{"a", "b"}, {"d"}},
		`a\ b "c\"d" 'e\f'`:            {{"a b", `c"d`, `e\f`}},
		`case x in p) q;; esac`:        {{"case", "x", "in", "p"}, {"q"}, {"esac"}},
		`a "not closed`:                {{"a", "not closed"}},
		`a $(b`:                        {{"b"}, {"a", "$()"}},
		``:                             nil,
	} {
		var got [][]string
		for _, s := range Segments(src) {
			got = append(got, s.Words)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q\n → %q\n   %q", src, got, want)
		}
	}
}

// What each redirection reads or writes: 0003, R-8 and R-9.
func TestFiles(t *testing.T) {
	for src, want := range map[string]string{
		`a 2>&1 >out.txt <in b`:            "a: >out.txt <in",
		`a &>x; b &>>y & c 2>>"z 1" >|w`:   "a: >x|b: >y|c: >z 1 >w",
		`a >/dev/null 2>/dev/stderr >&-`:   "a:",
		`a >&log`:                          "a: >log",
		`(a; b) > x && c`:                  "a:|b: >x|c:",
		"a <<X >y\nc > d\nX\nb <<< \"$z\"": "a: >y|b:",
		`a <(b >c)`:                        "b: >c|a:",
		`> x; a`:                           "a: >x",
		`a $(<x) >y; b`:                    "a: <x >y|b:",
		`a >/dev/shm/x 2>/dev/tty`:         "a: >/dev/shm/x",
	} {
		var got []string
		for _, s := range Segments(src) {
			x := s.Words[0] + ":"
			for _, f := range s.Files {
				if x += " <"; f.Writes {
					x = x[:len(x)-1] + ">"
				}
				x += f.Name
			}
			got = append(got, x)
		}
		if g := strings.Join(got, "|"); g != want {
			t.Errorf("%q → %q, expected %q", src, g, want)
		}
	}
}

func FuzzSegments(f *testing.F) {
	for _, s := range []string{"a && b", "$(`\"'", "<<", "<<X\n", "a=(", "${", "$((", "\\"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { // it does not hang, it does not fail and the positions exist
		for _, x := range Segments(s) {
			if x.StartedAt < 0 || x.StartedAt >= len(s) {
				t.Fatalf("%q: start %d", s, x.StartedAt)
			}
		}
	})
}

func TestQuoteAndBack(t *testing.T) {
	for _, s := range []string{"a", "", "a b", "it's", "$HOME", "a\nb", `\`, "ñ", "*", "-x=1"} {
		o, err := exec.Command("sh", "-c", "printf %s "+Quote(s)).Output()
		if err != nil || string(o) != s {
			t.Errorf("%q → %q", s, o)
		}
	}
}

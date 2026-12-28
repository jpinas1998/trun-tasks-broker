package shell

import (
	"os/exec"
	"reflect"
	"testing"
)

func TestSegmentos(t *testing.T) {
	for src, want := range map[string][][]string{
		`a b && c "d e" | f`:           {{"a", "b"}, {"c", "d e"}, {"f"}},
		`a 2>&1 >out.txt <in b`:        {{"a", "b"}},
		`a &>x; b &>>y & c`:            {{"a"}, {"b"}, {"c"}},
		`x "$(y 'z|w')" $((1|2)) ${v}`: {{"y", "z|w"}, {"x", "$()", "$((1|2))", "${v}"}},
		`diff <(a) <(b)`:               {{"a"}, {"b"}, {"diff"}},
		"a <<X b\nc\nX\nd":             {{"a", "b"}, {"d"}},
		`a\ b "c\"d" 'e\f'`:            {{"a b", `c"d`, `e\f`}},
		`case x in p) q;; esac`:        {{"case", "x", "in", "p"}, {"q"}, {"esac"}},
		`a "sin cerrar`:                {{"a", "sin cerrar"}},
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

func FuzzSegments(f *testing.F) {
	for _, s := range []string{"a && b", "$(`\"'", "<<", "<<X\n", "a=(", "${", "$((", "\\"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { // it does not hang, it does not fail and the positions exist
		for _, x := range Segments(s) {
			if x.StartedAt < 0 || x.StartedAt >= len(s) {
				t.Fatalf("%q: inicio %d", s, x.StartedAt)
			}
		}
	})
}

func TestCitarIdaYVuelta(t *testing.T) {
	for _, s := range []string{"a", "", "a b", "it's", "$HOME", "a\nb", `\`, "ñ", "*", "-x=1"} {
		o, err := exec.Command("sh", "-c", "printf %s "+Quote(s)).Output()
		if err != nil || string(o) != s {
			t.Errorf("%q → %q", s, o)
		}
	}
}

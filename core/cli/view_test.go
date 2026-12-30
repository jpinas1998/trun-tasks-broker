package cli

import "testing"

// A command with line breaks or tabs does not break the table.
func TestTrim(t *testing.T) {
	for s, want := range map[string]string{
		"":                       "",
		"\nQUEUED":               "\nQUEUED",
		"#1 sh -c a\n\tb\r\nc\n": "#1 sh -c a  b c",
		"1234567890123456789012": "1234567890123456789…",
	} {
		if got := trim(s, 20); got != want {
			t.Errorf("%q: %q and not %q", s, got, want)
		}
	}
}

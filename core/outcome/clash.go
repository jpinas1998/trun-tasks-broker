package outcome

import (
	"bufio"
	"bytes"
	"io"
	"regexp"
	"slices"
)

// The signs that two jobs got in each other's way, by what they say to the person (0006, R-7).
const (
	PortInUse      = "a port in use"
	DatabaseExists = "a database that already exists"
	DatabaseInUse  = "a database in use"
	DatabaseLocked = "a locked database"
)

var signs = []struct {
	what string
	re   *regexp.Regexp
}{
	{PortInUse, regexp.MustCompile(`(?i)EADDRINUSE|address already in use|\bport(?: \d+)? is (?:already )?(?:in use|being used|allocated|taken)|https?://\S+ is already used`)},
	{DatabaseExists, regexp.MustCompile(`(?i)\bdatabase "?[^"\s]+"? already exists|can't create database .*database exists`)},
	{DatabaseInUse, regexp.MustCompile(`(?i)\bdatabase "?[^"\s]+"? is being accessed by other users|other sessions? using the database`)},
	{DatabaseLocked, regexp.MustCompile(`(?i)\bdatabase (?:table |schema )?is locked|SQLITE_BUSY`)},
}

// hints are pieces, in lower case, of what the signs say: a line without any of them has no sign. The
// output of every job is read at its end, and may take 200 MB.
var hints = [][]byte{[]byte("eaddrinuse"), []byte("in use"), []byte("being used"), []byte("already used"), []byte("allocated"), []byte("taken"), []byte("database"), []byte("sqlite_busy")}

// mayHint says whether a line without colours is worth a closer look. low is room to work in.
func mayHint(l, low []byte) (bool, []byte) {
	low = append(low[:0], l...)
	for i, c := range low {
		if 'A' <= c && c <= 'Z' {
			low[i] = c + 'a' - 'A'
		}
	}
	return slices.ContainsFunc(hints, func(h []byte) bool { return bytes.Contains(low, h) }), low
}

// Signs says which signs of a clash there are in an output.
func Signs(r io.Reader) (found []string) {
	b := bufio.NewReaderSize(r, 64<<10)
	var low []byte
	for {
		l, err := b.ReadSlice('\n')        // a longer line is looked at in pieces
		if bytes.IndexByte(l, 0x1b) >= 0 { // a colour may be in the middle of what it says
			l = ansi.ReplaceAll(l, nil)
		}
		var may bool
		if may, low = mayHint(l, low); may {
			s := string(l)
			for _, x := range signs {
				if !slices.Contains(found, x.what) && x.re.MatchString(s) {
					found = append(found, x.what)
				}
			}
		}
		if err != nil && err != bufio.ErrBufferFull {
			slices.Sort(found)
			return found
		}
	}
}

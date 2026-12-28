package outcome

import (
	"bufio"
	"io"
	"regexp"
	"slices"
	"strings"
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

// Signs says which signs of a clash there are in an output.
func Signs(r io.Reader) (found []string) {
	b := bufio.NewReaderSize(r, 64<<10)
	for {
		l, err := b.ReadSlice('\n') // a longer line is looked at in pieces
		if s := string(l); strings.TrimSpace(s) != "" {
			s = ansi.ReplaceAllString(s, "")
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

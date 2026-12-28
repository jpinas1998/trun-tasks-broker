package daemon

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"trun/internal/config"
)

// This file reads the stored output of a job (0004, R-8 and R-22).

const (
	maxLines    = 5000
	maxWidth    = 4000    // a longer line is cut on the screen, not in the download
	maxQueue    = 8 << 20 // how much is read from the end, at most
	maxFindings = 500
)

// Output is the end of what a job wrote.
type Output struct {
	TextLine string `json:"text"`
	First    int    `json:"first"`             // number of its first line, from 1
	Lines    int    `json:"lines"`             // how many it has in total
	Bytes    int64  `json:"bytes"`             // how far it has been read: from there it goes on live
	Partial  int64  `json:"partial,omitempty"` // the ones the last line takes, if it is unfinished
}

type Finding struct {
	Line     int    `json:"line"`
	TextLine string `json:"text"`
}

type Findings struct {
	Total int       `json:"total"`
	Lines []Finding `json:"lines"`
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|\x1b[()][0-9A-B]|\x1b[=>78cDEHM]")

// Clean leaves an output as it would look on a terminal, without its colours: what is rewritten
// on the same line keeps the last of it.
func Clean(s string) string {
	s = strings.ReplaceAll(ansi.ReplaceAllString(s, ""), "\r\n", "\n")
	if !strings.ContainsAny(s, "\r\b\x00\x07") {
		return s
	}
	ls := strings.Split(s, "\n")
	for i, l := range ls {
		if l = strings.TrimRight(l, "\r"); strings.Contains(l, "\r") {
			l = l[strings.LastIndexByte(l, '\r')+1:]
		}
		ls[i] = strings.Map(func(r rune) rune {
			if r < ' ' && r != '\t' {
				return -1
			}
			return r
		}, l)
	}
	return strings.Join(ls, "\n")
}

func cut(l string) string {
	if len(l) <= maxWidth {
		return l
	}
	return strings.ToValidUTF8(l[:maxWidth], "") + "…"
}

func outputPath(id int) string { return config.Path("logs", strconv.Itoa(id)+".log") }

// readOutput gives the last lines of a log.
func readOutput(path string, lines int) (*Output, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if lines < 1 || lines > maxLines {
		lines = maxLines
	}
	// Counting the lines of 200 MB takes a tenth of a second: it is read whole, but only the end
	// is kept.
	total, sizeN := 0, int64(0)
	buf := make([]byte, 1<<20)
	last := byte('\n')
	for {
		n, err := f.Read(buf)
		if n > 0 {
			total += bytes.Count(buf[:n], []byte{'\n'})
			sizeN += int64(n)
			last = buf[n-1]
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if last != '\n' {
		total++
	}
	since := max(0, sizeN-maxQueue)
	b := make([]byte, sizeN-since)
	if n, err := f.ReadAt(b, since); err != nil && err != io.EOF {
		return nil, err
	} else {
		b = b[:n]
	}
	if since > 0 { // what is left of the cut line is no good
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	halves := int64(len(b) - 1 - bytes.LastIndexByte(b, '\n'))
	ls := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(b) == 0 {
		ls = nil
	}
	ls = ls[max(0, len(ls)-lines):]
	r := &Output{First: total - len(ls) + 1, Lines: total, Bytes: sizeN, Partial: halves}
	for i, l := range ls {
		ls[i] = cut(Clean(l))
	}
	r.TextLine = strings.Join(ls, "\n")
	return r, nil
}

// findOutput looks in the whole output, ignoring letter case.
func findOutput(ctx context.Context, path, what string) (*Findings, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	what = strings.ToLower(what)
	r := &Findings{Lines: []Finding{}}
	b := bufio.NewReaderSize(f, 1<<20)
	for n := 1; ; n++ {
		var l []byte
		for {
			p, err := b.ReadSlice('\n')
			if len(l) < maxQueue {
				l = append(l, p...)
			}
			if err == nil {
				break
			}
			if err == io.EOF {
				if len(l) == 0 {
					return r, nil
				}
				break
			}
			if !errors.Is(err, bufio.ErrBufferFull) {
				return nil, err
			}
		}
		if n%10000 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if t := Clean(strings.TrimSuffix(string(l), "\n")); strings.Contains(strings.ToLower(t), what) {
			if r.Total++; len(r.Lines) < maxFindings {
				r.Lines = append(r.Lines, Finding{n, cut(t)})
			}
		}
	}
}

// streak reads a log while it grows, until the job ends.
type streak struct {
	ctx  context.Context
	f    *os.File
	goOn func() bool
	end  bool
}

func (s *streak) Read(b []byte) (int, error) {
	for {
		n, err := s.f.Read(b)
		if n > 0 {
			return n, nil
		}
		if err != nil && err != io.EOF {
			return 0, err
		}
		if s.end {
			return 0, io.EOF
		}
		if !s.goOn() {
			s.end = true // one more round: the last of it may have been written just before
			continue
		}
		select {
		case <-s.ctx.Done():
			return 0, s.ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if f := Replaced(s.f); f != nil {
			s.f.Close()
			s.f = f
		}
	}
}

// Replaced opens again a log that is being followed if it has started again, in another file,
// because its job is being repeated; nil if it has not.
func Replaced(f *os.File) *os.File {
	is, err := os.Stat(f.Name())
	if err != nil {
		return nil
	}
	if was, err := f.Stat(); err != nil || os.SameFile(was, is) {
		return nil
	}
	n, err := os.Open(f.Name())
	if err != nil {
		return nil
	}
	return n
}

func (s *streak) Close() error { return s.f.Close() }

func follow(ctx context.Context, path string, since int64, goOn func() bool) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err == nil && since > st.Size() { // it has started again since it was read
		since = 0
	}
	if _, err := f.Seek(since, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return &streak{ctx: ctx, f: f, goOn: goOn}, nil
}

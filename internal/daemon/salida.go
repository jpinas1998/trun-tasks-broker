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

// Este fichero lee la salida guardada de un trabajo (0004, R-8 y R-22).

const (
	maxLines    = 5000
	maxWidth    = 4000    // una línea más larga se corta en la pantalla, no en la descarga
	maxQueue    = 8 << 20 // lo que se lee del final, como mucho
	maxFindings = 500
)

// Salida es el final de lo que escribió un trabajo.
type Output struct {
	TextLine string `json:"texto"`
	First    int    `json:"primera"`          // número de su primera línea, desde 1
	Lines    int    `json:"lineas"`           // las que tiene en total
	Bytes    int64  `json:"bytes"`            // hasta dónde se ha leído: desde ahí sigue en directo
	Means    int64  `json:"medias,omitempty"` // los que ocupa la última línea, si está sin terminar
}

type Finding struct {
	Line     int    `json:"linea"`
	TextLine string `json:"texto"`
}

type Findings struct {
	Total int       `json:"total"`
	Lines []Finding `json:"lineas"`
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|\x1b[()][0-9A-B]|\x1b[=>78cDEHM]")

// Limpia deja una salida como se vería en un terminal, sin sus colores: lo que se reescribe
// en la misma línea se queda con lo último.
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

// leerSalida da las últimas líneas de un registro.
func readOutput(path string, lines int) (*Output, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if lines < 1 || lines > maxLines {
		lines = maxLines
	}
	// Contar las líneas de 200 MB tarda una décima: se lee entero, pero solo se guarda el final.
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
	if since > 0 { // lo que queda de la línea cortada no vale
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
	r := &Output{First: total - len(ls) + 1, Lines: total, Bytes: sizeN, Means: halves}
	for i, l := range ls {
		ls[i] = cut(Clean(l))
	}
	r.TextLine = strings.Join(ls, "\n")
	return r, nil
}

// buscarSalida mira en toda la salida, sin distinguir mayúsculas.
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

// seguida lee un registro mientras crece, hasta que el trabajo termina.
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
			s.end = true // una vuelta más: lo último pudo escribirse justo antes
			continue
		}
		select {
		case <-s.ctx.Done():
			return 0, s.ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		// Al repetirse el trabajo, el registro empieza de nuevo.
		if st, err := s.f.Stat(); err == nil {
			if p, err := s.f.Seek(0, io.SeekCurrent); err == nil && p > st.Size() {
				_, _ = s.f.Seek(0, io.SeekStart)
			}
		}
	}
}

func (s *streak) Close() error { return s.f.Close() }

func follow(ctx context.Context, path string, since int64, goOn func() bool) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(since, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return &streak{ctx: ctx, f: f, goOn: goOn}, nil
}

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
	maxLineas    = 5000
	maxAncho     = 4000    // una línea más larga se corta en la pantalla, no en la descarga
	maxCola      = 8 << 20 // lo que se lee del final, como mucho
	maxHallazgos = 500
)

// Salida es el final de lo que escribió un trabajo.
type Salida struct {
	Texto   string `json:"texto"`
	Primera int    `json:"primera"`          // número de su primera línea, desde 1
	Lineas  int    `json:"lineas"`           // las que tiene en total
	Bytes   int64  `json:"bytes"`            // hasta dónde se ha leído: desde ahí sigue en directo
	Medias  int64  `json:"medias,omitempty"` // los que ocupa la última línea, si está sin terminar
}

type Hallazgo struct {
	Linea int    `json:"linea"`
	Texto string `json:"texto"`
}

type Hallazgos struct {
	Total  int        `json:"total"`
	Lineas []Hallazgo `json:"lineas"`
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|\x1b[()][0-9A-B]|\x1b[=>78cDEHM]")

// Limpia deja una salida como se vería en un terminal, sin sus colores: lo que se reescribe
// en la misma línea se queda con lo último.
func Limpia(s string) string {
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

func cortar(l string) string {
	if len(l) <= maxAncho {
		return l
	}
	return strings.ToValidUTF8(l[:maxAncho], "") + "…"
}

func rutaSalida(id int) string { return config.Ruta("logs", strconv.Itoa(id)+".log") }

// leerSalida da las últimas líneas de un registro.
func leerSalida(ruta string, lineas int) (*Salida, error) {
	f, err := os.Open(ruta)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if lineas < 1 || lineas > maxLineas {
		lineas = maxLineas
	}
	// Contar las líneas de 200 MB tarda una décima: se lee entero, pero solo se guarda el final.
	total, tam := 0, int64(0)
	buf := make([]byte, 1<<20)
	ultimo := byte('\n')
	for {
		n, err := f.Read(buf)
		if n > 0 {
			total += bytes.Count(buf[:n], []byte{'\n'})
			tam += int64(n)
			ultimo = buf[n-1]
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if ultimo != '\n' {
		total++
	}
	desde := max(0, tam-maxCola)
	b := make([]byte, tam-desde)
	if n, err := f.ReadAt(b, desde); err != nil && err != io.EOF {
		return nil, err
	} else {
		b = b[:n]
	}
	if desde > 0 { // lo que queda de la línea cortada no vale
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	medias := int64(len(b) - 1 - bytes.LastIndexByte(b, '\n'))
	ls := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(b) == 0 {
		ls = nil
	}
	ls = ls[max(0, len(ls)-lineas):]
	r := &Salida{Primera: total - len(ls) + 1, Lineas: total, Bytes: tam, Medias: medias}
	for i, l := range ls {
		ls[i] = cortar(Limpia(l))
	}
	r.Texto = strings.Join(ls, "\n")
	return r, nil
}

// buscarSalida mira en toda la salida, sin distinguir mayúsculas.
func buscarSalida(ctx context.Context, ruta, que string) (*Hallazgos, error) {
	f, err := os.Open(ruta)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	que = strings.ToLower(que)
	r := &Hallazgos{Lineas: []Hallazgo{}}
	b := bufio.NewReaderSize(f, 1<<20)
	for n := 1; ; n++ {
		var l []byte
		for {
			p, err := b.ReadSlice('\n')
			if len(l) < maxCola {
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
		if t := Limpia(strings.TrimSuffix(string(l), "\n")); strings.Contains(strings.ToLower(t), que) {
			if r.Total++; len(r.Lineas) < maxHallazgos {
				r.Lineas = append(r.Lineas, Hallazgo{n, cortar(t)})
			}
		}
	}
}

// seguida lee un registro mientras crece, hasta que el trabajo termina.
type seguida struct {
	ctx   context.Context
	f     *os.File
	sigue func() bool
	fin   bool
}

func (s *seguida) Read(b []byte) (int, error) {
	for {
		n, err := s.f.Read(b)
		if n > 0 {
			return n, nil
		}
		if err != nil && err != io.EOF {
			return 0, err
		}
		if s.fin {
			return 0, io.EOF
		}
		if !s.sigue() {
			s.fin = true // una vuelta más: lo último pudo escribirse justo antes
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

func (s *seguida) Close() error { return s.f.Close() }

func seguir(ctx context.Context, ruta string, desde int64, sigue func() bool) (io.ReadCloser, error) {
	f, err := os.Open(ruta)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(desde, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return &seguida{ctx: ctx, f: f, sigue: sigue}, nil
}

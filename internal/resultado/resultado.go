// Package resultado lee la salida de pytest, Django, Vitest y Jest para sacar los
// recuentos y los fallos (RF-63 a RF-65).
package resultado

import (
	"regexp"
	"strconv"
	"strings"
)

type Fallo struct {
	Fichero string `json:"fichero"`
	Linea   int    `json:"linea,omitempty"`
	Test    string `json:"test,omitempty"`
	Mensaje string `json:"mensaje,omitempty"`
}

type Resumen struct {
	Runner   string  `json:"runner"`
	OK       int     `json:"aprobados"`
	Fallidos int     `json:"fallidos"`
	Omitidos int     `json:"omitidos"`
	Fallos   []Fallo `json:"fallos,omitempty"`
}

// Cero indica que el runner no llegó a ejecutar ningún test.
func (r *Resumen) Cero() bool { return r.OK+r.Fallidos == 0 }

var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\x07]*\x07")

var analizadores = map[string]func([]string) *Resumen{"pytest": pytest, "vitest": vitest, "jest": jest, "django": django}

// Conoce dice si trun sabe leer el resumen de ese runner. Si lo conoce y no hay resumen, es
// que no llegó a correr.
func Conoce(runner string) bool { return analizadores[runner] != nil }

// Analizar devuelve nil si la salida no trae un resumen reconocible. Con runner
// vacío o desconocido los prueba todos.
func Analizar(runner, salida string) *Resumen {
	salida = strings.ReplaceAll(ansi.ReplaceAllString(salida, ""), "\r\n", "\n")
	l := strings.Split(salida, "\n")
	if f, ok := analizadores[runner]; ok {
		return f(l)
	}
	for _, n := range []string{"pytest", "vitest", "jest", "django"} {
		if r := analizadores[n](l); r != nil {
			return r
		}
	}
	return nil
}

var (
	pyFinal   = regexp.MustCompile(`^(?:=+ )?((?:\d+ [a-z]+(?:, )?)+|no tests ran|no tests collected.*) in [\d.:]+`)
	pyCuenta  = regexp.MustCompile(`(\d+) ([a-z]+)`)
	pyFallo   = regexp.MustCompile(`^(?:FAILED|ERROR) (\S+?\.py)(?:::(\S+(?:\[.*?\])?))?(?: - (.*))?$`)
	pyCabeza  = regexp.MustCompile(`^_+ (?:ERROR (?:at \w+ of|collecting) )?(.+?) _+$`)
	pyLugar   = regexp.MustCompile(`^(\S+\.py):(\d+): `)
	vtTests   = regexp.MustCompile(`^\s+Tests\s+(.*\(\d+\)|no tests)\s*$`)
	vtFallo   = regexp.MustCompile(`^\s*FAIL\s+(?:\|[^|]+\|\s+)?(\S+)(?:\s+\[.*\])?(?: > (.*))?$`)
	vtLugar   = regexp.MustCompile(`^\s*❯ (?:.*\s)?\(?([^\s()]+):(\d+):\d+\)?$`)
	jsTests   = regexp.MustCompile(`^Tests:\s+(.*\d+ total)`)
	jsFichero = regexp.MustCompile(`^FAIL\s+(?:\S+\s+)?(\S+\.[cm]?[jt]sx?)`)
	jsLugar   = regexp.MustCompile(`^\s+at .*?\(?([^\s()]+):(\d+):\d+\)?$`)
	djCuenta  = regexp.MustCompile(`^Ran (\d+) tests? in `)
	djFinal   = regexp.MustCompile(`^(?:OK|FAILED|NO TESTS RAN)(?: \((.*)\))?$`)
	djSuma    = regexp.MustCompile(`([a-z ]+)=(\d+)`)
	djFallo   = regexp.MustCompile(`^(?:FAIL|ERROR|UNEXPECTED SUCCESS): (\S+) \(([^\s()]+)\)(.*)$`)
	djLugar   = regexp.MustCompile(`^  File "([^"]+)", line (\d+)`)
	djObjeto  = regexp.MustCompile(` \[<object object at 0x[0-9a-f]+>\]`) // un subtest en paralelo
	cuentaJS  = regexp.MustCompile(`(\d+) (passed|failed|skipped|todo|pending)`)
)

func pytest(l []string) *Resumen {
	r := &Resumen{Runner: "pytest"}
	fin := -1
	for i := len(l) - 1; i >= 0; i-- {
		if m := pyFinal.FindStringSubmatch(l[i]); m != nil {
			fin = i
			for _, c := range pyCuenta.FindAllStringSubmatch(m[1], -1) {
				n, _ := strconv.Atoi(c[1])
				switch c[2] {
				case "passed", "xpassed":
					r.OK += n
				case "failed", "error", "errors":
					r.Fallidos += n
				case "skipped", "xfailed":
					r.Omitidos += n
				case "test", "tests", "collected": // --collect-only
					return nil
				}
			}
			break
		}
	}
	if fin < 0 {
		return nil
	}
	// Línea de cada fallo: la última mención a su fichero dentro de su bloque.
	lugares := map[string][][2]string{}
	cab := ""
	for _, x := range l[:fin] {
		if m := pyCabeza.FindStringSubmatch(x); m != nil {
			cab = m[1]
		} else if strings.HasPrefix(x, "=====") {
			cab = ""
		} else if m := pyLugar.FindStringSubmatch(x); m != nil && cab != "" {
			lugares[cab] = append(lugares[cab], [2]string{m[1], m[2]})
		}
	}
	for _, x := range l[:fin] {
		m := pyFallo.FindStringSubmatch(x)
		if m == nil {
			continue
		}
		f := Fallo{Fichero: m[1], Test: m[2], Mensaje: m[3]}
		nombre := strings.ReplaceAll(m[2], "::", ".")
		if nombre == "" {
			nombre = m[1]
		}
		for _, d := range lugares[nombre] {
			if d[0] == m[1] || strings.HasSuffix(m[1], d[0]) {
				f.Linea, _ = strconv.Atoi(d[1])
			}
		}
		r.Fallos = append(r.Fallos, f)
	}
	return r
}

// django lee el resumen de `manage.py test`, que es el de unittest.
func django(l []string) *Resumen {
	r := &Resumen{Runner: "django"}
	fin, estado := -1, []string(nil)
	for i := len(l) - 1; i >= 0 && fin < 0; i-- {
		if djCuenta.MatchString(l[i]) {
			fin = i
		} else if m := djFinal.FindStringSubmatch(l[i]); m != nil {
			estado = m
		}
	}
	if fin < 0 || estado == nil { // lo cortaron antes de acabar
		return nil
	}
	for _, c := range djSuma.FindAllStringSubmatch(estado[1], -1) {
		n, _ := strconv.Atoi(c[2])
		switch strings.TrimSpace(c[1]) {
		case "failures", "errors", "unexpected successes":
			r.Fallidos += n
		case "skipped", "expected failures":
			r.Omitidos += n
		}
	}
	malos := map[string]bool{} // un test puede fallar varias veces, una por subtest
	for i := 1; i < fin; i++ {
		m := djFallo.FindStringSubmatch(l[i])
		if m == nil || !strings.HasPrefix(l[i-1], "=====") && !strings.HasPrefix(l[i-1], "UNEXPECTED SUCCESS: ") {
			continue
		}
		f := falloDjango(m)
		if !strings.HasPrefix(m[1], "setUp") && !strings.HasPrefix(m[1], "tearDown") { // estos no cuentan como test
			malos[m[1]+m[2]] = true
		}
		traza := false
		for _, x := range l[i+1 : fin] {
			if strings.HasPrefix(x, "=====") {
				break
			}
			if p := djLugar.FindStringSubmatch(x); p != nil {
				traza, f.Mensaje = true, "" // vale el de la última excepción de la cadena
				if strings.HasSuffix("/"+p[1], "/"+f.Fichero) {
					f.Linea, _ = strconv.Atoi(p[2])
				}
			} else if traza && f.Mensaje == "" && x != "" && x[0] != ' ' {
				f.Mensaje = x
			}
		}
		r.Fallos = append(r.Fallos, f)
	}
	n, _ := strconv.Atoi(djCuenta.FindStringSubmatch(l[fin])[1])
	mal := len(malos)
	if len(r.Fallos) == 0 {
		mal = r.Fallidos
	}
	r.OK = max(0, n-r.Omitidos-mal)
	return r
}

// falloDjango saca el fichero y el nombre de «test_x (app.tests.test_a.Clase.test_x)». Antes
// de Python 3.11 el nombre no se repetía: así sale igual en dos equipos con otra versión.
func falloDjango(m []string) Fallo {
	nombre, ruta := m[1], strings.TrimSuffix(m[2], "."+m[1])
	if strings.HasPrefix(ruta, "unittest.loader._FailedTest") { // no se pudo cargar
		return Fallo{Fichero: strings.ReplaceAll(nombre, ".", "/") + ".py"}
	}
	if i := strings.LastIndex(ruta, "."); i >= 0 && !strings.HasSuffix(nombre, "Module") {
		nombre, ruta = ruta[i+1:]+"."+nombre, ruta[:i]
	}
	return Fallo{Fichero: strings.ReplaceAll(ruta, ".", "/") + ".py", Test: nombre + djObjeto.ReplaceAllString(m[3], "")}
}

func (r *Resumen) contarJS(s string) {
	for _, c := range cuentaJS.FindAllStringSubmatch(s, -1) {
		n, _ := strconv.Atoi(c[1])
		switch c[2] {
		case "passed":
			r.OK += n
		case "failed":
			r.Fallidos += n
		default:
			r.Omitidos += n
		}
	}
}

func vitest(l []string) *Resumen {
	r := &Resumen{Runner: "vitest"}
	visto := false
	for _, x := range l {
		if m := vtTests.FindStringSubmatch(x); m != nil {
			*r = Resumen{Runner: "vitest"}
			r.contarJS(m[1])
			visto = true
		} else if strings.HasPrefix(x, "No test files found") {
			visto = true
		}
	}
	if !visto {
		return nil
	}
	vistos := map[string]bool{}
	for i, x := range l {
		m := vtFallo.FindStringSubmatch(x)
		if m == nil || vistos[m[1]+m[2]] {
			continue
		}
		vistos[m[1]+m[2]] = true
		f := Fallo{Fichero: m[1], Test: m[2]}
		for _, y := range l[i+1:] {
			if vtFallo.MatchString(y) || strings.HasPrefix(strings.TrimSpace(y), "⎯⎯⎯") {
				if f.Mensaje != "" {
					break
				}
				continue
			}
			if f.Mensaje == "" {
				f.Mensaje = strings.TrimSpace(y)
			}
			if p := vtLugar.FindStringSubmatch(y); p != nil && strings.HasSuffix(p[1], f.Fichero) {
				f.Linea, _ = strconv.Atoi(p[2])
				break
			}
		}
		r.Fallos = append(r.Fallos, f)
	}
	return r
}

func jest(l []string) *Resumen {
	r := &Resumen{Runner: "jest"}
	visto := false
	for _, x := range l {
		if m := jsTests.FindStringSubmatch(x); m != nil {
			*r = Resumen{Runner: "jest"}
			r.contarJS(m[1])
			visto = true
		} else if strings.HasPrefix(x, "No tests found, exiting") {
			visto = true
		}
	}
	if !visto {
		return nil
	}
	fichero := ""
	vistos := map[string]bool{}
	for i, x := range l {
		if m := jsFichero.FindStringSubmatch(x); m != nil {
			fichero = strings.TrimPrefix(m[1], "./")
			continue
		}
		n, ok := strings.CutPrefix(x, "  ● ")
		if !ok || fichero == "" || strings.HasPrefix(n, "Console") || vistos[fichero+n] {
			continue
		}
		vistos[fichero+n] = true
		f := Fallo{Fichero: fichero, Test: n}
		for _, y := range l[i+1:] {
			if strings.HasPrefix(y, "  ● ") || jsFichero.MatchString(y) || strings.HasPrefix(y, "Test Suites:") {
				break
			}
			if f.Mensaje == "" {
				f.Mensaje = strings.TrimSpace(y)
			}
			if p := jsLugar.FindStringSubmatch(y); p != nil && strings.HasSuffix(p[1], fichero) {
				f.Linea, _ = strconv.Atoi(p[2])
				break
			}
		}
		r.Fallos = append(r.Fallos, f)
	}
	return r
}

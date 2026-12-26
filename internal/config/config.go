// Package config lee la configuración global (~/.trun/config.toml) y la de cada
// repo (.trun.toml). La del repo sobrescribe a la global (sección 6 de la spec).
package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

type Admision struct {
	Presupuesto     any     `toml:"presupuesto"` // fracción (0.75) o número entero de núcleos
	CPUHigh         float64 `toml:"cpu_high"`
	CPULow          float64 `toml:"cpu_low"`
	AdmitSpacingS   float64 `toml:"admit_spacing_s"`
	Concurrencia    any     `toml:"concurrencia"` // "repo" | "worktree" | N
	LocalPreference float64 `toml:"local_preference_s"`
	EsperaEquipoS   float64 `toml:"espera_equipo_s"` // a un equipo que no recibe y es el único que puede
}

type SO struct {
	MacPolitica        string  `toml:"mac_politica"`
	MacBackgroundAbove float64 `toml:"mac_background_above"`
	LinuxPolitica      string  `toml:"linux_politica"`
	Nice               int     `toml:"nice"`
	HilosBlasAUno      bool    `toml:"hilos_blas_a_uno"`
}

type Limpieza struct {
	WorkTTLDays int     `toml:"work_ttl_days"`
	LogTTLDays  int     `toml:"log_ttl_days"`
	MinFreeGB   float64 `toml:"min_free_gb"` // con menos disco, no recibe trabajos de otros
}

type Vigilante struct {
	Activo       bool     `toml:"activo"`
	WatchCPUPct  float64  `toml:"watch_cpu_pct"`
	WatchSeconds float64  `toml:"watch_seconds"`
	ListaBlanca  []string `toml:"lista_blanca"`
}

type Panel struct {
	Puerto int `toml:"puerto"`
}

type Red struct {
	Puerto int `toml:"puerto"` // el mismo en todos los equipos
}

// Perfil es una regla que reconoce un tipo de comando (RF-31). Los punteros
// distinguen "no definido" de "a cero" al combinar niveles.
type Perfil struct {
	Patrones    []string `toml:"patrones"`
	Nucleos     *int     `toml:"nucleos"`
	Remoto      *bool    `toml:"remoto"`
	Requiere    []string `toml:"requiere"`
	VueltaLocal string   `toml:"vuelta_a_local"`
	Salidas     []string `toml:"salidas"` // nil: no lo dice; vacío: ninguna
	Repetir     *bool    `toml:"repetir"` // un script que se puede lanzar dos veces
}

type Tarea struct {
	Run         string   `toml:"run"`
	Descripcion string   `toml:"descripcion"`
	Requiere    []string `toml:"requiere"`
	VueltaLocal string   `toml:"vuelta_a_local"`
	Perfil      string   `toml:"perfil"`
	Nucleos     *int     `toml:"nucleos"`
	Salidas     []string `toml:"salidas"`
	Repetir     *bool    `toml:"repetir"`
}

type Global struct {
	Admision  Admision          `toml:"admision"`
	SO        SO                `toml:"so"`
	Limpieza  Limpieza          `toml:"limpieza"`
	Vigilante Vigilante         `toml:"vigilante"`
	Panel     Panel             `toml:"panel"`
	Red       Red               `toml:"red"`
	Copia     Variables         `toml:"copia"`
	Perfiles  map[string]Perfil `toml:"perfil"`
}

// Variables de tu terminal, para todos los proyectos (0003, R-8 y R-13).
type Variables struct {
	Viajan   []string `toml:"variables"`
	SeQuedan []string `toml:"se_quedan"` // con una de estas, el trabajo no sale de aquí
}

type Proyecto struct {
	Raiz     string `toml:"-"` // directorio del .trun.toml
	Proyecto struct {
		Nombre       string   `toml:"nombre"`
		Concurrencia any      `toml:"concurrencia"`
		Requiere     []string `toml:"requiere"`
	} `toml:"proyecto"`
	Dependencias struct {
		Lockfiles []string `toml:"lockfiles"`
		Instalar  string   `toml:"instalar"`
	} `toml:"dependencias"`
	Copia struct {
		Incluir   []string `toml:"incluir"`   // ignorados por git que sí se copian
		Variables []string `toml:"variables"` // de tu terminal, que sí viajan
	} `toml:"copia"`
	Perfiles map[string]Perfil `toml:"perfil"`
	Tareas   map[string]Tarea  `toml:"tarea"`
}

// Dir es la carpeta de estado de trun; TRUN_HOME permite aislarla.
func Dir() string {
	if d := os.Getenv("TRUN_HOME"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".trun")
}

func Ruta(partes ...string) string { return filepath.Join(append([]string{Dir()}, partes...)...) }

func PorDefecto() Global {
	return Global{
		Admision: Admision{Presupuesto: 0.75, CPUHigh: 85, CPULow: 70, AdmitSpacingS: 1.5, Concurrencia: "repo", LocalPreference: 20, EsperaEquipoS: 600},
		SO:       SO{MacPolitica: "auto", MacBackgroundAbove: 60, LinuxPolitica: "auto", Nice: 10, HilosBlasAUno: true},
		Limpieza: Limpieza{WorkTTLDays: 30, LogTTLDays: 7, MinFreeGB: 5},
		Vigilante: Vigilante{Activo: true, WatchCPUPct: 200, WatchSeconds: 60,
			ListaBlanca: []string{"Google Chrome", "Safari", "Camtasia", "Code", "trund"}},
		Panel: Panel{Puerto: 7878},
		Red:   Red{Puerto: 7879},
	}
}

const (
	fichero = "config.toml"
	valida  = "config.valida.toml" // la última que valió, entera
	leida   = "config.leida.json"  // los ajustes comunes que decía el fichero
)

// Cargar lee la configuración global. Si el fichero tiene errores, está vacío o se ha
// borrado, devuelve la última que valió junto con el error: ni trun deja de ejecutar
// (RNF-06) ni una errata cambia nada (0004, R-24).
func Cargar() (Global, error) {
	antes, habia := ultimaValida()
	b, err := os.ReadFile(Ruta(fichero))
	switch {
	case os.IsNotExist(err) && !habia:
		return antes, nil
	case os.IsNotExist(err):
		return antes, fmt.Errorf("falta %s: siguen los ajustes que había", Ruta(fichero))
	case err != nil:
		return antes, err
	case strings.TrimSpace(string(b)) == "" && habia:
		return antes, fmt.Errorf("config.toml está vacío: siguen los ajustes que había")
	}
	return interpretar(string(b), antes)
}

func ultimaValida() (Global, bool) {
	b, err := os.ReadFile(Ruta(valida))
	if err != nil {
		return PorDefecto(), false
	}
	g, err := interpretar(string(b), PorDefecto())
	return g, err == nil
}

// GuardarValida apunta la configuración en uso. Solo lo hace el servicio.
func GuardarValida(g Global) error {
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(g); err != nil {
		return err
	}
	if a, err := os.ReadFile(Ruta(valida)); err == nil && string(a) == b.String() {
		return nil
	}
	return EscribirAtomico(Ruta(valida), []byte(b.String()), 0o600)
}

func Interpretar(texto string) (Global, error) { return interpretar(texto, PorDefecto()) }

// interpretar lee texto encima de base: un ajuste que falta sigue como estaba. Los
// perfiles y las variables son los del texto, para que se puedan quitar.
func interpretar(texto string, base Global) (Global, error) {
	g := base
	g.Perfiles, g.Copia = nil, Variables{}
	if _, err := toml.Decode(texto, &g); err != nil {
		return base, fmt.Errorf("config.toml: %w", enClaro(err, texto))
	}
	if err := g.validar(); err != nil {
		return base, fmt.Errorf("config.toml: %w", err)
	}
	return g, nil
}

// enClaro dice en qué línea está el fallo y qué clave es. Lo que hay tras el «=» no se
// repite: puede ser un secreto.
func enClaro(err error, texto string) error {
	var p toml.ParseError
	if !errors.As(err, &p) {
		return err
	}
	ls := strings.Split(texto, "\n")
	n := p.Position.Line
	if n < 1 || n > len(ls) {
		return err
	}
	for n > 1 && strings.TrimSpace(ls[n-1]) == "" { // el error es de la última con algo
		n--
	}
	que, _, valor := strings.Cut(strings.TrimSpace(ls[n-1]), "=")
	if que = strings.TrimSpace(que); que == "" {
		return fmt.Errorf("la línea %d no se entiende", n)
	}
	if r := []rune(que); len(r) > 40 {
		que = string(r[:40]) + "…"
	}
	if valor {
		return fmt.Errorf("línea %d: el valor de %s no vale", n, que)
	}
	return fmt.Errorf("línea %d: no se entiende %q", n, que)
}

func (g Global) validar() error {
	a := g.Admision
	switch {
	case !presupuestoValido(a.Presupuesto):
		return fmt.Errorf("admision.presupuesto debe ser una fracción entre 0 y 1 (0.75) o un número entero de núcleos")
	case a.CPUHigh <= 0 || a.CPUHigh > 100 || a.CPULow <= 0 || a.CPULow > a.CPUHigh:
		return fmt.Errorf("admision: debe cumplirse 0 < cpu_low ≤ cpu_high ≤ 100")
	case a.AdmitSpacingS < 0:
		return fmt.Errorf("admision.admit_spacing_s no puede ser negativo")
	case a.EsperaEquipoS < 0 || a.LocalPreference < 0:
		return fmt.Errorf("admision: los tiempos de espera no pueden ser negativos")
	case g.Limpieza.MinFreeGB < 0:
		return fmt.Errorf("limpieza.min_free_gb no puede ser negativo")
	case !diasValidos(g.Limpieza.LogTTLDays) || !diasValidos(g.Limpieza.WorkTTLDays):
		return fmt.Errorf("limpieza: los días van de 1 a %d", maxDias)
	case !puertoValido(g.Red.Puerto) || !puertoValido(g.Panel.Puerto) || g.Red.Puerto == g.Panel.Puerto:
		return fmt.Errorf("red.puerto y panel.puerto deben ser distintos y estar entre 1024 y 65535")
	case g.SO.Nice < 0 || g.SO.Nice > 20:
		return fmt.Errorf("so.nice debe estar entre 0 y 20")
	}
	if _, _, err := Concurrencia(a.Concurrencia); err != nil {
		return err
	}
	if !uno(g.SO.MacPolitica, "auto", "background", "nice", "none") {
		return fmt.Errorf("so.mac_politica: %q no es auto, background, nice ni none", g.SO.MacPolitica)
	}
	if !uno(g.SO.LinuxPolitica, "auto", "background", "systemd", "nice", "none") {
		return fmt.Errorf("so.linux_politica: %q no es auto, background, systemd, nice ni none", g.SO.LinuxPolitica)
	}
	return validarPerfiles(g.Perfiles)
}

const maxDias = 365

func diasValidos(n int) bool  { return n >= 1 && n <= maxDias }
func puertoValido(n int) bool { return n >= 1024 && n <= 65535 }

func validarPerfiles(ps map[string]Perfil) error {
	for n, p := range ps {
		if p.Nucleos != nil && *p.Nucleos < 1 {
			return fmt.Errorf("perfil.%s.nucleos debe ser al menos 1", n)
		}
		if p.VueltaLocal != "" && !uno(p.VueltaLocal, "permitir", "prohibir", "avisar") {
			return fmt.Errorf("perfil.%s.vuelta_a_local: %q no es permitir, prohibir ni avisar", n, p.VueltaLocal)
		}
	}
	return nil
}

func uno(v string, ops ...string) bool {
	for _, o := range ops {
		if v == o {
			return true
		}
	}
	return false
}

// Concurrencia interpreta "repo", "worktree" o un número N de trabajos por repo.
func Concurrencia(v any) (modo string, n int, err error) {
	switch x := v.(type) {
	case nil:
		return "repo", 1, nil
	case string:
		if uno(x, "repo", "worktree") {
			return x, 1, nil
		}
	case int64:
		if x >= 1 {
			return "repo", int(x), nil
		}
	case int:
		if x >= 1 {
			return "repo", x, nil
		}
	}
	return "repo", 1, fmt.Errorf("concurrencia: %v no es \"repo\", \"worktree\" ni un número ≥ 1", v)
}

// NucleosPresupuesto son los núcleos que esta máquina dedica a trun (RF-13).
// Un entero son núcleos y un decimal, una fracción: `1` es un núcleo y `1.0`,
// todos.
func (g Global) NucleosPresupuesto(logicos int) int {
	n := 1
	switch p := g.Admision.Presupuesto.(type) {
	case int64:
		n = int(p)
	case float64:
		n = int(math.Floor(float64(logicos)*p + 1e-9))
	}
	return max(1, min(n, logicos))
}

func presupuestoValido(v any) bool {
	switch p := v.(type) {
	case int64:
		return p >= 1
	case float64:
		return p > 0 && p <= 1
	}
	return false
}

func Logicos() int { return runtime.NumCPU() }

// CargarProyecto busca .trun.toml desde dir hacia arriba, sin salir del repo.
func CargarProyecto(dir string) (*Proyecto, error) {
	for d := dir; ; {
		f := filepath.Join(d, ".trun.toml")
		if b, err := os.ReadFile(f); err == nil {
			p := &Proyecto{Raiz: d}
			if _, err := toml.Decode(string(b), p); err != nil {
				return nil, fmt.Errorf("%s: %w", f, enClaro(err, string(b)))
			}
			if p.Proyecto.Concurrencia != nil {
				if _, _, err := Concurrencia(p.Proyecto.Concurrencia); err != nil {
					return nil, fmt.Errorf("%s: %w", f, err)
				}
			}
			if err := validarPerfiles(p.Perfiles); err != nil {
				return nil, fmt.Errorf("%s: %w", f, err)
			}
			for _, i := range p.Copia.Incluir { // nada de fuera del proyecto viaja
				if !filepath.IsLocal(i) {
					return nil, fmt.Errorf("%s: copia.incluir: %q no está dentro del proyecto", f, i)
				}
			}
			return p, nil
		}
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return nil, nil
		}
		padre := filepath.Dir(d)
		if padre == d {
			return nil, nil
		}
		d = padre
	}
}

// Inicial es el config.toml que escribe `trun setup`, con los valores por
// defecto a la vista.
const Inicial = `# Configuración de trun en esta máquina. Se puede cambiar en caliente con
# ` + "`trun config set <sección.clave> <valor>`" + `.

[admision]
presupuesto = 0.75            # fracción de núcleos, o un entero
cpu_high = 85                 # % CPU total: deja de admitir
cpu_low = 70                  # % CPU total: vuelve a admitir
admit_spacing_s = 1.5
concurrencia = "repo"         # repo | worktree | N
local_preference_s = 20
espera_equipo_s = 600         # al único equipo que puede, si ahora no recibe trabajos

[so]
mac_politica = "auto"         # auto | background | nice | none
mac_background_above = 60
linux_politica = "auto"       # auto | background | systemd | nice | none
nice = 10
hilos_blas_a_uno = true

[limpieza]
work_ttl_days = 30
log_ttl_days = 7
min_free_gb = 5               # con menos disco libre, no recibe trabajos de otros

[vigilante]
activo = true
watch_cpu_pct = 200
watch_seconds = 60
lista_blanca = ["Google Chrome", "Safari", "Camtasia", "Code", "trund"]

[panel]
puerto = 7878

[red]
puerto = 7879                 # el mismo en todos los equipos
`

// EscribirAtomico sustituye un fichero sin dejarlo nunca a medias (RNF-09). Si
// es un enlace simbólico, escribe en su destino.
func EscribirAtomico(ruta string, datos []byte, modo os.FileMode) error {
	if r, err := filepath.EvalSymlinks(ruta); err == nil {
		ruta = r
	}
	t, err := os.CreateTemp(filepath.Dir(ruta), "."+filepath.Base(ruta)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	if _, err = t.Write(datos); err == nil {
		err = t.Chmod(modo)
	}
	if err == nil {
		err = t.Sync()
	}
	if e := t.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(t.Name(), ruta)
}

// DePartida es lo que se escribe si no hay config.toml: los ajustes que había, si se ha
// borrado, y no los de fábrica, que irían a todos los equipos (0004, R-24).
func DePartida() []byte {
	if _, habia := ultimaValida(); habia {
		if b, err := os.ReadFile(Ruta(valida)); err == nil {
			return append([]byte("# trun ha rehecho este fichero con los ajustes que había, porque faltaba.\n"), b...)
		}
	}
	return []byte(Inicial)
}

// Fijar cambia una clave de config.toml conservando el resto del fichero y sus
// comentarios (RF-23). valor es un literal TOML o un texto suelto.
func Fijar(clave, valor string) error {
	return FijarVarios([][2]string{{clave, valor}})
}

// FijarVarios cambia varias claves a la vez: valen todas o ninguna.
func FijarVarios(cambios [][2]string) error {
	defer aSolas()()
	b, err := os.ReadFile(Ruta(fichero))
	if os.IsNotExist(err) || err == nil && strings.TrimSpace(string(b)) == "" {
		b = DePartida()
	} else if err != nil {
		return err
	}
	base, _ := ultimaValida()
	nuevo := string(b)
	for _, c := range cambios {
		i := strings.LastIndex(c[0], ".")
		if i <= 0 || i == len(c[0])-1 {
			return fmt.Errorf("la clave debe ser sección.clave, por ejemplo admision.cpu_high")
		}
		nuevo = fijarEn(nuevo, c[0][:i], c[0][i+1:], literal(c[1]))
	}
	g := base
	g.Perfiles = nil
	md, err := toml.Decode(nuevo, &g)
	if err != nil {
		return enClaro(err, nuevo)
	}
	for _, u := range md.Undecoded() {
		for _, c := range cambios {
			if u.String() == c[0] {
				return fmt.Errorf("no existe la clave %s", c[0])
			}
		}
	}
	if err := g.validar(); err != nil {
		return err
	}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	return EscribirAtomico(Ruta(fichero), []byte(nuevo), 0o600)
}

// aSolas hace esperar a otro trun que esté cambiando config.toml: se lee, se cambia y se
// escribe entero, y a la vez uno de los dos cambios se perdería. Si no puede, sigue.
func aSolas() (soltar func()) {
	_ = os.MkdirAll(Dir(), 0o700)
	f, err := os.Open(Dir())
	if err != nil {
		return func() {}
	}
	for hasta := time.Now().Add(2 * time.Second); time.Now().Before(hasta); time.Sleep(5 * time.Millisecond) {
		if e := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != syscall.EWOULDBLOCK && e != syscall.EINTR {
			break
		}
	}
	return func() { f.Close() }
}

func literal(valor string) string {
	var prueba map[string]any
	if _, err := toml.Decode("v = "+valor, &prueba); err != nil {
		return fmt.Sprintf("%q", valor)
	}
	return valor
}

func fijarEn(texto, sec, k, valor string) string {
	lineas := strings.Split(strings.TrimRight(texto, "\n"), "\n")
	raiz, dentro, fin := true, false, -1
	suelta := -1 // la última «sección.clave» de antes de las secciones: también vale así
	for i, l := range lineas {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") {
			raiz, dentro = false, strings.HasPrefix(t, "["+sec+"]")
			if dentro {
				fin = i
			}
			continue
		}
		c := k
		switch {
		case raiz && strings.HasPrefix(t, sec+"."):
			c, suelta = sec+"."+k, i
		case dentro && t != "":
			fin = i
		default:
			continue
		}
		n, resto, ok := strings.Cut(t, "=")
		if !ok || strings.TrimSpace(n) != c {
			continue
		}
		nueva := c + " = " + valor
		if j := strings.Index(resto, " #"); j >= 0 && !strings.ContainsAny(resto[:j], "\"[") || strings.Count(resto, `"`) == 2 && j > strings.LastIndex(resto, `"`) {
			nueva = fmt.Sprintf("%-29s %s", nueva, strings.TrimSpace(resto[j:]))
		}
		lineas[i] = nueva
		return strings.Join(lineas, "\n") + "\n"
	}
	nueva := k + " = " + valor
	if fin < 0 && suelta >= 0 {
		fin, nueva = suelta, sec+"."+nueva
	}
	if fin < 0 {
		lineas = append(lineas, "", "["+sec+"]", nueva)
	} else {
		lineas = append(lineas[:fin+1], append([]string{nueva}, lineas[fin+1:]...)...)
	}
	return strings.Join(lineas, "\n") + "\n"
}

// Valor devuelve una clave de la configuración efectiva, por ejemplo
// admision.cpu_high.
func Valor(clave string) (any, error) {
	g, err := Cargar()
	if err != nil {
		return nil, err
	}
	// De los ajustes comunes, el que se usa: el del grupo, si trun no lo pudo escribir aquí.
	if uso, hay := ultimaValida(); hay {
		dice, leida, valen := g.Compartidos(), Leida(), uso.Compartidos()
		maps.DeleteFunc(valen, func(k, _ string) bool { return dice[k] != leida[k] }) // recién editado
		if n, err := g.Probar(valen); err == nil {
			g = n
		}
	}
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(g); err != nil {
		return nil, err
	}
	var m map[string]any
	if _, err := toml.Decode(b.String(), &m); err != nil {
		return nil, err
	}
	var v any = m
	for _, p := range strings.Split(clave, ".") {
		t, ok := v.(map[string]any)
		if !ok || t[p] == nil {
			return nil, fmt.Errorf("no existe la clave %s", clave)
		}
		v = t[p]
	}
	return v, nil
}

package cliente

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"trun/internal/config"
	"trun/internal/copia"
	"trun/internal/daemon"
	"trun/internal/perfil"
	"trun/internal/plan"
	"trun/internal/remoto"
	"trun/internal/sistema"
)

const (
	maxSinGit   = 500 << 20
	soloConHost = plan.PorOrden
)

// Variables de tu terminal que viajan (R-13): ninguna lleva secretos.
var viajan = []string{"LANG", "LC_ALL", "TZ", "CI", "TERM", "COLUMNS", "NO_COLOR", "FORCE_COLOR",
	"CLAUDECODE", "CODEX_SANDBOX", "CODEX_THREAD_ID", "CODEX_CI"}

// quieto es por qué un trabajo no sale de este equipo.
type quieto struct {
	porque string
	como   string // qué declarar para que salga
	duro   bool   // ni con --host (R-8)
	dilo   bool   // el resumen lo cuenta aunque no haya nada que declarar
}

// saludar pregunta a trund qué equipos hay y decide si el trabajo puede salir de este. cod
// es distinto de cero si no se puede cumplir lo que se ha pedido.
func (e *ejecucion) saludar() (cod int) {
	e.ped = e.pedido()
	e.ped.Requiere = append(slices.Clone(e.ped.Requiere), perfil.Exige(e.argv, e.cwd)...)
	r, err := Consultar(daemon.Mensaje{T: "hello", Host: e.o.Host, Pedido: &e.ped})
	if err != nil {
		if r.Codigo != "" {
			e.s.Error(r.Codigo, err.Error())
			return SalidaUso
		}
		if e.o.Local || strings.EqualFold(e.o.Host, sistema.Nombre()) { // sin trund, este equipo sí se sabe cuál es
			e.ped.Aqui = soloConHost
		}
		e.sinTrund = err
		return 0
	}
	e.otros = r.Otros
	switch {
	case e.o.Local:
		e.ped.Aqui = soloConHost
	case e.o.Host != "" && !r.Fuera:
		e.ped.Aqui = soloConHost
	case e.o.Host != "":
		e.ped.Host = r.Clave
	case e.otros == 0 && !e.ped.Prohibir:
		e.ped.Host = r.Clave // uno que se vincule mientras espera no lo cambia
	}
	if e.o.Motivo != "" {
		e.nota("Solo en este equipo, con --local: %s", e.censor.Limpiar(e.o.Motivo))
	}
	if e.ped.Aqui != "" || e.otros == 0 {
		if e.o.Local && e.o.Motivo == "" && e.agente && e.otros > 0 { // RF-08
			if e.seQueda(r.Queda).porque == "" {
				e.s.Aviso("LOCAL_FORCED", "se queda en este equipo porque lleva --local, y podría ir a otro")
			}
			e.callada, e.salidas, e.conocidas = false, nil, false // corre aquí igual que sin preguntarlo
		}
		return e.faltaAqui()
	}
	// Lo que este equipo no puede hacer sale aunque no se sepa qué deja, como con --host.
	e.quieto = e.seQueda(r.Queda)
	if e.quieto.porque != "" && !e.quieto.duro && (e.o.Host != "" || r.SinAqui != "") {
		e.aCiegas = true
	} else if e.quieto.porque != "" {
		switch {
		case e.o.Host != "":
			fmt.Fprintf(os.Stderr, "trun: no puede ir a otro equipo: %s\n", e.quieto.porque)
			return SalidaUso
		case e.ped.Prohibir:
			e.s.Error(plan.SinVuelta, "no puede salir de aquí ("+e.quieto.porque+"), y `vuelta_a_local = \"prohibir\"` no lo deja correr aquí")
			return SalidaReintentar
		}
		e.ped.Aqui = e.quieto.porque
		return e.faltaAqui()
	}
	e.deps = e.dependencias()
	e.ped.Herramientas = perfil.Herramientas(e.argv, e.cwd, e.deps)
	if b := filepath.Base(e.argv[0]); !existe(e.argv[0], e.vars) && !slices.Contains(e.ped.Herramientas, b) {
		if sistema.Anuncia(b) {
			e.ped.Herramientas = append(e.ped.Herramientas, b)
		} else {
			e.ped.SinAqui = b
		}
	}
	e.ped.Lock, e.ped.Toml = e.huellas()
	e.alias = perfil.Alias(e.argv, e.vars, e.cwd, e.raiz)
	e.informes = perfil.Informes(e.deVerdad(e.argv), e.cwd, e.raiz)
	return 0
}

// deVerdad escribe las rutas del proyecto como son, sin los enlaces por los que se llegó.
func (e *ejecucion) deVerdad(ps []string) []string {
	for _, a := range slices.Backward(slices.Sorted(maps.Keys(e.alias))) { // la más larga antes
		ps = remoto.Traducir(ps, a, e.alias[a])
	}
	return ps
}

// faltaAqui: solo va a correr aquí, así que el programa tiene que estar.
func (e *ejecucion) faltaAqui() int {
	if existe(e.argv[0], e.vars) {
		return 0
	}
	e.s.Error("COMMAND_NOT_FOUND", "no se encuentra el comando "+e.argv[0])
	return SalidaNoExiste
}

// seQueda aplica R-8 y R-9.
func (e *ejecucion) seQueda(queda string) quieto {
	ctx := context.Background()
	conHost := e.o.Host != ""
	if !e.clase.Remoto && !conHost {
		return quieto{porque: "su perfil tiene `remoto = false`"}
	}
	datos, callada := entrada()
	if datos || callada && !e.repite {
		return quieto{porque: "recibe datos por la entrada estándar", duro: true}
	}
	e.callada = callada
	if v := usaDeAqui(e.cfg.Copia.SeQuedan, slices.Concat(e.vars, e.argv)); v != "" {
		return quieto{porque: "usa " + v + ", que es de este equipo (`se_quedan` en config.toml)", duro: true}
	}
	if p := perfil.NoSale(e.argv, e.vars, e.cwd, e.raiz); p != "" {
		return quieto{porque: p, duro: true}
	}
	// Con git también: hay quien guarda así su configuración.
	if h, err := os.UserHomeDir(); err == nil && (resuelta(h) == e.raiz || strings.HasPrefix(resuelta(h), strings.TrimSuffix(e.raiz, "/")+"/")) {
		return quieto{porque: "es tu carpeta personal, no un proyecto", duro: true}
	}
	if !e.repo.ConGit() && e.origen.Pesa(maxSinGit) > maxSinGit {
		return quieto{porque: "la carpeta no usa git y pasa de 500 MB", duro: true}
	}
	ajenos, _, err := e.origen.Dentro(ctx)
	switch {
	case err != nil:
		return quieto{porque: "no se puede leer el proyecto: " + err.Error(), duro: true}
	case len(ajenos) > 0:
		return quieto{porque: "tiene otro repositorio dentro (" + ajenos[0] + ")", duro: true}
	}
	return e.porSalidas(ctx, queda)
}

// usaDeAqui dice cuál de esas variables lleva puesta el trabajo, vacía si ninguna (R-8). Lo
// que dice el comando, también dentro de un `sh -c`, manda sobre el terminal.
func usaDeAqui(nombres, comando []string) string {
	puesta := func(v string) bool {
		return !slices.Contains([]string{"", "0", "false", "no", "off"}, strings.ToLower(v))
	}
	for _, n := range nombres {
		valores := []string{os.Getenv(n)}
		re := regexp.MustCompile(`(?:^|\W)` + regexp.QuoteMeta(n) + `=["']?([^\s;&"']*)`)
		if ms := re.FindAllStringSubmatch(strings.Join(comando, "\n"), -1); ms != nil {
			valores = nil
			for _, m := range ms {
				valores = append(valores, m[1])
			}
		}
		if slices.ContainsFunc(valores, puesta) {
			return n
		}
	}
	return ""
}

// porSalidas decide qué ficheros vuelven, y si por ellos el trabajo no puede salir.
func (e *ejecucion) porSalidas(ctx context.Context, queda string) quieto {
	declaradas := e.clase.Salidas != nil
	if declaradas {
		base := e.cwd
		if e.proy != nil {
			base = resuelta(e.proy.Raiz)
		}
		for _, s := range e.clase.Salidas {
			if rel, err := filepath.Rel(e.raiz, filepath.Join(base, s)); err == nil && filepath.IsLocal(rel) && rel != "." {
				e.salidas = append(e.salidas, filepath.ToSlash(rel))
			}
		}
	}
	if e.clase.Nombre == perfil.Test {
		return quieto{}
	}
	tipos := false
	if !declaradas {
		var sabe bool
		if e.salidas, sabe, tipos = perfil.Deja(e.argv, e.cwd, e.raiz); !sabe {
			return quieto{porque: "trun no sabe qué ficheros deja", como: e.declarar(`["dist"]`)}
		}
		if queda != "" {
			return quieto{porque: "la otra vez dejó más ficheros de los que trun conoce", como: queda}
		}
		e.conocidas = true
	}
	for _, s := range e.salidas {
		if e.conocidas && e.origen.ConRepo(s) { // al sustituirla se perdería
			return quieto{porque: "hay un repositorio en " + s, duro: true}
		}
		if ns, err := e.origen.Siguen(ctx, s); err != nil || len(ns) > 0 {
			return quieto{porque: "git sigue lo que deja (" + s + ")", dilo: true}
		}
	}
	if !tipos {
		if env := e.origen.Secretos(ctx); len(env) > 0 {
			return quieto{porque: "hay un " + env[0] + " que git ignora y no se copia", como: e.incluir(env)}
		}
	}
	return quieto{}
}

// declarar escribe la línea de .trun.toml que dice qué ficheros deja este trabajo.
func (e *ejecucion) declarar(lista string) string {
	donde := "[perfil." + e.clase.Nombre + "]"
	if e.nombreTarea != "" {
		donde = "[tarea." + e.nombreTarea + "]"
	}
	return fmt.Sprintf("`salidas = %s` en %s de .trun.toml (o `[]` si no deja nada)", lista, donde)
}

func (e *ejecucion) incluir(fs []string) string {
	return fmt.Sprintf("`incluir = %s` en [copia] de .trun.toml", e.enToml(fs[:min(len(fs), 3)]))
}

// enToml escribe una lista de rutas del proyecto como van en .trun.toml: relativas a su
// carpeta. Una cadena de JSON también lo es de TOML.
func (e *ejecucion) enToml(fs []string) string {
	var r []string
	for _, f := range fs {
		if e.proy != nil {
			if rel, err := filepath.Rel(resuelta(e.proy.Raiz), filepath.Join(e.raiz, f)); err == nil {
				f = filepath.ToSlash(rel)
			}
		}
		b, _ := json.Marshal(f)
		r = append(r, string(b))
	}
	return "[" + strings.Join(r, ", ") + "]"
}

// dependencias son las instalaciones que hacen falta allí: las del proyecto, si las
// declara, o las que trun reconoce (R-14).
func (e *ejecucion) dependencias() []perfil.Dependencia {
	ds := perfil.Dependencias(e.argv, e.cwd, e.raiz)
	if e.proy == nil {
		return ds
	}
	x := e.proy.Dependencias
	rel, err := filepath.Rel(e.raiz, e.proy.Raiz)
	if err != nil || x.Instalar == "" && len(x.Lockfiles) == 0 {
		return ds
	}
	d := perfil.Dependencia{Dir: filepath.ToSlash(rel), Lockfiles: x.Lockfiles, Instalar: []string{"/bin/sh", "-c", x.Instalar}}
	for _, o := range ds {
		if o.Dir != d.Dir {
			continue
		}
		if x.Instalar == "" {
			d.Instalar, d.Herramienta = o.Instalar, o.Herramienta
		}
		if len(x.Lockfiles) == 0 {
			d.Lockfiles = o.Lockfiles
		}
	}
	if d.Instalar[len(d.Instalar)-1] == "" {
		return ds
	}
	return []perfil.Dependencia{d}
}

// huellas del lockfile y de .trun.toml: al cambiar, un equipo marcado vuelve a contar.
func (e *ejecucion) huellas() (lock, toml string) {
	var b []byte
	for _, d := range e.deps {
		for _, l := range d.Lockfiles {
			c, _ := os.ReadFile(filepath.Join(e.raiz, d.Dir, l))
			b = append(append(b, l...), c...)
		}
	}
	if len(b) > 0 {
		lock = copia.Huella(string(b))
	}
	if e.proy != nil {
		c, _ := os.ReadFile(filepath.Join(e.proy.Raiz, ".trun.toml"))
		toml = copia.Huella(string(c))
	}
	return lock, toml
}

// queViaja son las variables que van con el trabajo.
func (e *ejecucion) queViaja() (r []string) {
	ns := slices.Concat(viajan, e.cfg.Copia.Viajan)
	if e.proy != nil {
		ns = append(ns, e.proy.Copia.Variables...)
	}
	for _, n := range ns {
		if v, ok := os.LookupEnv(n); ok {
			r = append(r, n+"="+v)
		}
	}
	return r
}

var noNombre = regexp.MustCompile(`[^\p{L}\p{N}._@-]+`)

// copiaDe es el nombre de la carpeta en el otro equipo: se entiende al verlo, y la huella
// evita que dos carpetas compartan copia (R-12).
func (e *ejecucion) copiaDe() string {
	return strings.TrimLeft(noNombre.ReplaceAllString(e.repo.Nombre+"@"+e.repo.Arbol, "-"), ".-") + "-" + copia.Huella(e.raiz)
}

func mascara() int {
	m := syscall.Umask(0)
	syscall.Umask(m)
	return m
}

// pedido es lo que trund necesita para elegir equipo.
func (e *ejecucion) pedido() daemon.Pedido {
	conc, nombre := e.cfg.Admision.Concurrencia, ""
	if e.proy != nil {
		nombre = e.proy.Proyecto.Nombre
		if e.proy.Proyecto.Concurrencia != nil {
			conc = e.proy.Proyecto.Concurrencia
		}
	}
	modo, n, _ := config.Concurrencia(conc)
	rel, _ := filepath.Rel(e.raiz, e.cwd)
	return daemon.Pedido{Proyecto: e.repo.Proyecto(nombre), Carpeta: e.raiz, Modo: modo, Max: n, Nucleos: e.pedidos(), Runner: e.clase.Runner,
		Suelto: e.proy == nil && !e.repo.ConGit(), Prohibir: e.clase.VueltaLocal == "prohibir", Requiere: e.requiere, SuEspera: e.o.MaxEspera >= 0,
		Huella: copia.Huella(strings.Join(slices.Concat([]string{rel}, e.vars, e.argv), "\x00"))}
}

// lista nombra unos cuantos ficheros y cuenta el resto.
func lista(ns []string) string {
	const n = 5
	if len(ns) <= n {
		return strings.Join(ns, ", ")
	}
	return fmt.Sprintf("%s y %d más", strings.Join(ns[:n], ", "), len(ns)-n)
}

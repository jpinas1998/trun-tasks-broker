package client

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
	maxWithoutGit = 500 << 20
	onlyWithHost  = plan.ByOrder
)

// Variables de tu terminal que viajan (R-13): ninguna lleva secretos.
var travel = []string{"LANG", "LC_ALL", "TZ", "CI", "TERM", "COLUMNS", "NO_COLOR", "FORCE_COLOR",
	"CLAUDECODE", "CODEX_SANDBOX", "CODEX_THREAD_ID", "CODEX_CI"}

// quieto es por qué un trabajo no sale de este equipo.
type staying struct {
	why   string
	how   string // qué declarar para que salga
	hard  bool   // ni con --host (R-8)
	sayIt bool   // el resumen lo cuenta aunque no haya nada que declarar
}

// saludar pregunta a trund qué equipos hay y decide si el trabajo puede salir de este. cod
// es distinto de cero si no se puede cumplir lo que se ha pedido.
func (e *execution) greet() (code int) {
	e.ped = e.request()
	e.ped.Requires = append(slices.Clone(e.ped.Requires), profile.Needs(e.argv, e.cwd)...)
	r, err := Ask(daemon.Msg{T: "hello", Host: e.o.Host, Request: &e.ped})
	if err != nil {
		if r.Code != "" {
			e.s.Error(r.Code, err.Error())
			return ExitUsage
		}
		if e.o.Local || strings.EqualFold(e.o.Host, system.Name()) { // sin trund, este equipo sí se sabe cuál es
			e.ped.Here = onlyWithHost
		}
		e.noTrund = err
		return 0
	}
	e.others = r.Others
	switch {
	case e.o.Local:
		e.ped.Here = onlyWithHost
	case e.o.Host != "" && !r.Away:
		e.ped.Here = onlyWithHost
	case e.o.Host != "":
		e.ped.Host = r.Key
	case e.others == 0 && !e.ped.Forbid:
		e.ped.Host = r.Key // uno que se vincule mientras espera no lo cambia
	}
	if e.o.Reason != "" {
		e.remark("Solo en este equipo, con --local: %s", e.censor.Redact(e.o.Reason))
	}
	if e.ped.Here != "" || e.others == 0 {
		if e.o.Local && e.o.Reason == "" && e.agent && e.others > 0 { // RF-08
			if e.staysHere(r.Stays).why == "" {
				e.s.Notice("LOCAL_FORCED", "se queda en este equipo porque lleva --local, y podría ir a otro")
			}
			e.quiet, e.outputs, e.known = false, nil, false // corre aquí igual que sin preguntarlo
		}
		return e.missingHere()
	}
	// Lo que este equipo no puede hacer sale aunque no se sepa qué deja, como con --host.
	e.staying = e.staysHere(r.Stays)
	if e.staying.why != "" && !e.staying.hard && (e.o.Host != "" || r.NotHere != "") {
		e.blindly = true
	} else if e.staying.why != "" {
		switch {
		case e.o.Host != "":
			fmt.Fprintf(os.Stderr, "trun: no puede ir a otro equipo: %s\n", e.staying.why)
			return ExitUsage
		case e.ped.Forbid:
			e.s.Error(plan.NoFallback, "no puede salir de aquí ("+e.staying.why+"), y `vuelta_a_local = \"prohibir\"` no lo deja correr aquí")
			return ExitRetry
		}
		e.ped.Here = e.staying.why
		return e.missingHere()
	}
	e.deps = e.dependencies()
	e.ped.Tools = profile.Tools(e.argv, e.cwd, e.deps)
	if b := filepath.Base(e.argv[0]); !exists(e.argv[0], e.vars) && !slices.Contains(e.ped.Tools, b) {
		if system.Announces(b) {
			e.ped.Tools = append(e.ped.Tools, b)
		} else {
			e.ped.NotHere = b
		}
	}
	e.ped.Lock, e.ped.Toml = e.fingerprints()
	e.alias = profile.Alias(e.argv, e.vars, e.cwd, e.root)
	e.reports = profile.Reports(e.resolved(e.argv), e.cwd, e.root)
	return 0
}

// deVerdad escribe las rutas del proyecto como son, sin los enlaces por los que se llegó.
func (e *execution) resolved(ps []string) []string {
	for _, a := range slices.Backward(slices.Sorted(maps.Keys(e.alias))) { // la más larga antes
		ps = remote.Translate(ps, a, e.alias[a])
	}
	return ps
}

// faltaAqui: solo va a correr aquí, así que el programa tiene que estar.
func (e *execution) missingHere() int {
	if exists(e.argv[0], e.vars) {
		return 0
	}
	e.s.Error("COMMAND_NOT_FOUND", "no se encuentra el comando "+e.argv[0])
	return ExitNotFound
}

// seQueda aplica R-8 y R-9.
func (e *execution) staysHere(stays string) staying {
	ctx := context.Background()
	withHost := e.o.Host != ""
	if !e.class.Remote && !withHost {
		return staying{why: "su perfil tiene `remoto = false`"}
	}
	data, quiet := input()
	if data || quiet && !e.repeats {
		return staying{why: "recibe datos por la entrada estándar", hard: true}
	}
	e.quiet = quiet
	if v := usesFromHere(e.cfg.Copy.StayHere, slices.Concat(e.vars, e.argv)); v != "" {
		return staying{why: "usa " + v + ", que es de este equipo (`se_quedan` en config.toml)", hard: true}
	}
	if p := profile.StaysHere(e.argv, e.vars, e.cwd, e.root); p != "" {
		return staying{why: p, hard: true}
	}
	// Con git también: hay quien guarda así su configuración.
	if h, err := os.UserHomeDir(); err == nil && (resolvedDir(h) == e.root || strings.HasPrefix(resolvedDir(h), strings.TrimSuffix(e.root, "/")+"/")) {
		return staying{why: "es tu carpeta personal, no un proyecto", hard: true}
	}
	if !e.repo.HasGit() && e.origin.Weighs(maxWithoutGit) > maxWithoutGit {
		return staying{why: "la carpeta no usa git y pasa de 500 MB", hard: true}
	}
	guests, _, err := e.origin.Inside(ctx)
	switch {
	case err != nil:
		return staying{why: "no se puede leer el proyecto: " + err.Error(), hard: true}
	case len(guests) > 0:
		return staying{why: "tiene otro repositorio dentro (" + guests[0] + ")", hard: true}
	}
	return e.perOutputs(ctx, stays)
}

// usaDeAqui dice cuál de esas variables lleva puesta el trabajo, vacía si ninguna (R-8). Lo
// que dice el comando, también dentro de un `sh -c`, manda sobre el terminal.
func usesFromHere(names, command []string) string {
	putOn := func(v string) bool {
		return !slices.Contains([]string{"", "0", "false", "no", "off"}, strings.ToLower(v))
	}
	for _, n := range names {
		values := []string{os.Getenv(n)}
		re := regexp.MustCompile(`(?:^|\W)` + regexp.QuoteMeta(n) + `=["']?([^\s;&"']*)`)
		if ms := re.FindAllStringSubmatch(strings.Join(command, "\n"), -1); ms != nil {
			values = nil
			for _, m := range ms {
				values = append(values, m[1])
			}
		}
		if slices.ContainsFunc(values, putOn) {
			return n
		}
	}
	return ""
}

// porSalidas decide qué ficheros vuelven, y si por ellos el trabajo no puede salir.
func (e *execution) perOutputs(ctx context.Context, stays string) staying {
	declaredOnes := e.class.Outputs != nil
	if declaredOnes {
		base := e.cwd
		if e.projConfig != nil {
			base = resolvedDir(e.projConfig.Root)
		}
		for _, s := range e.class.Outputs {
			if rel, err := filepath.Rel(e.root, filepath.Join(base, s)); err == nil && filepath.IsLocal(rel) && rel != "." {
				e.outputs = append(e.outputs, filepath.ToSlash(rel))
			}
		}
	}
	if e.class.Name == profile.Test {
		return staying{}
	}
	kinds := false
	if !declaredOnes {
		var knowledge bool
		if e.outputs, knowledge, kinds = profile.Leaves(e.argv, e.cwd, e.root); !knowledge {
			return staying{why: "trun no sabe qué ficheros deja", how: e.declare(`["dist"]`)}
		}
		if stays != "" {
			return staying{why: "la otra vez dejó más ficheros de los que trun conoce", how: stays}
		}
		e.known = true
	}
	for _, s := range e.outputs {
		if e.known && e.origin.WithRepo(s) { // al sustituirla se perdería
			return staying{why: "hay un repositorio en " + s, hard: true}
		}
		if ns, err := e.origin.Tracked(ctx, s); err != nil || len(ns) > 0 {
			return staying{why: "git sigue lo que deja (" + s + ")", sayIt: true}
		}
	}
	if !kinds {
		if env := e.origin.Secrets(ctx); len(env) > 0 {
			return staying{why: "hay un " + env[0] + " que git ignora y no se copia", how: e.include(env)}
		}
	}
	return staying{}
}

// declarar escribe la línea de .trun.toml que dice qué ficheros deja este trabajo.
func (e *execution) declare(list string) string {
	where := "[perfil." + e.class.Name + "]"
	if e.taskName != "" {
		where = "[tarea." + e.taskName + "]"
	}
	return fmt.Sprintf("`salidas = %s` en %s de .trun.toml (o `[]` si no deja nada)", list, where)
}

func (e *execution) include(fs []string) string {
	return fmt.Sprintf("`incluir = %s` en [copia] de .trun.toml", e.toToml(fs[:min(len(fs), 3)]))
}

// enToml escribe una lista de rutas del proyecto como van en .trun.toml: relativas a su
// carpeta. Una cadena de JSON también lo es de TOML.
func (e *execution) toToml(fs []string) string {
	var r []string
	for _, f := range fs {
		if e.projConfig != nil {
			if rel, err := filepath.Rel(resolvedDir(e.projConfig.Root), filepath.Join(e.root, f)); err == nil {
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
func (e *execution) dependencies() []profile.Dependency {
	ds := profile.Dependencies(e.argv, e.cwd, e.root)
	if e.projConfig == nil {
		return ds
	}
	x := e.projConfig.Dependencies
	rel, err := filepath.Rel(e.root, e.projConfig.Root)
	if err != nil || x.Install == "" && len(x.Lockfiles) == 0 {
		return ds
	}
	d := profile.Dependency{Dir: filepath.ToSlash(rel), Lockfiles: x.Lockfiles, Install: []string{"/bin/sh", "-c", x.Install}}
	for _, o := range ds {
		if o.Dir != d.Dir {
			continue
		}
		if x.Install == "" {
			d.Install, d.ToolName = o.Install, o.ToolName
		}
		if len(x.Lockfiles) == 0 {
			d.Lockfiles = o.Lockfiles
		}
	}
	if d.Install[len(d.Install)-1] == "" {
		return ds
	}
	return []profile.Dependency{d}
}

// huellas del lockfile y de .trun.toml: al cambiar, un equipo marcado vuelve a contar.
func (e *execution) fingerprints() (lock, toml string) {
	var b []byte
	for _, d := range e.deps {
		for _, l := range d.Lockfiles {
			c, _ := os.ReadFile(filepath.Join(e.root, d.Dir, l))
			b = append(append(b, l...), c...)
		}
	}
	if len(b) > 0 {
		lock = mirror.Fingerprint(string(b))
	}
	if e.projConfig != nil {
		c, _ := os.ReadFile(filepath.Join(e.projConfig.Root, ".trun.toml"))
		toml = mirror.Fingerprint(string(c))
	}
	return lock, toml
}

// queViaja son las variables que van con el trabajo.
func (e *execution) whatTravels() (r []string) {
	ns := slices.Concat(travel, e.cfg.Copy.Travel)
	if e.projConfig != nil {
		ns = append(ns, e.projConfig.Copy.Variables...)
	}
	for _, n := range ns {
		if v, ok := os.LookupEnv(n); ok {
			r = append(r, n+"="+v)
		}
	}
	return r
}

var notName = regexp.MustCompile(`[^\p{L}\p{N}._@-]+`)

// copiaDe es el nombre de la carpeta en el otro equipo: se entiende al verlo, y la huella
// evita que dos carpetas compartan copia (R-12).
func (e *execution) mirrorOf() string {
	return strings.TrimLeft(notName.ReplaceAllString(e.repo.Name+"@"+e.repo.Tree, "-"), ".-") + "-" + mirror.Fingerprint(e.root)
}

func mask() int {
	m := syscall.Umask(0)
	syscall.Umask(m)
	return m
}

// pedido es lo que trund necesita para elegir equipo.
func (e *execution) request() daemon.Request {
	conc, name := e.cfg.Admission.Concurrency, ""
	if e.projConfig != nil {
		name = e.projConfig.Project.Name
		if e.projConfig.Project.Concurrency != nil {
			conc = e.projConfig.Project.Concurrency
		}
	}
	mode, n, _ := config.Concurrency(conc)
	rel, _ := filepath.Rel(e.root, e.cwd)
	return daemon.Request{Project: e.repo.Project(name), Folder: e.root, Mode: mode, Max: n, Cores: e.requested(), Runner: e.class.Runner,
		Loose: e.projConfig == nil && !e.repo.HasGit(), Forbid: e.class.LocalFallback == "prohibir", Requires: e.requires, OwnWait: e.o.MaxWait >= 0,
		Fingerprint: mirror.Fingerprint(strings.Join(slices.Concat([]string{rel}, e.vars, e.argv), "\x00"))}
}

// lista nombra unos cuantos ficheros y cuenta el resto.
func list(ns []string) string {
	const n = 5
	if len(ns) <= n {
		return strings.Join(ns, ", ")
	}
	return fmt.Sprintf("%s y %d más", strings.Join(ns[:n], ", "), len(ns)-n)
}

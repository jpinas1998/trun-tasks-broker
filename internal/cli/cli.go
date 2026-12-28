// Package cli interprets the command line (section 7.1).
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"trun/internal/cliente"
	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/hook"
	"trun/internal/instalar"
	"trun/internal/version"
)

const helpText = `trun ejecuta trabajos pesados cuando hay CPU libre.

Uso:
  trun [opciones] [VAR=valor…] <comando>    ejecuta un comando
  trun [opciones] <tarea> [args] [-- flags]  ejecuta una tarea de .trun.toml

Opciones:
  --cores N        núcleos que pide (por defecto, los de su perfil)
  --timeout S      lo termina a los S segundos y devuelve 124
  --max-wait S     abandona la cola a los S segundos y devuelve 75
  --local          solo aquí, si necesita algo de este equipo; si no, trun elige
  --reason TEXTO   con --local, qué necesita de este equipo; un agente tiene que decirlo
  --host NOMBRE    solo en ese equipo
  --no-rewrite     no ajusta los workers del runner
  --dry-run        dice qué haría, sin ejecutar nada
  --json           mensajes de trun en JSON, por stderr
  --quiet          sin mensajes de trun, salvo avisos y errores

Consultar:
  trun status [--json]   qué se ejecuta y qué espera
  trun top               lo mismo, en vivo
  trun stats [--days N] [--json]  lo que más CPU gasta
  trun logs <id> [-f]    salida de un trabajo
  trun tasks             tareas de este repo
  trun panel             abre el panel en el navegador

Controlar:
  trun cancel <id>       cancela un trabajo; uno de otro equipo, <equipo>/<id>
  trun bump <id>         lo pone el primero de la cola
  trun pause | resume    pausa o reanuda la cola
  trun config [get [clave] | set <clave> <valor>]

Tus equipos:
  trun link              vincula otros equipos de tu cuenta de Tailscale
  trun unlink <equipo>   lo quita de todos
  trun order [equipo…]   enseña o cambia a cuál van primero los trabajos; --free, al más libre
  trun drain <equipo>    deja de mandarle trabajos; undrain vuelve a mandárselos
  trun unlock <equipo>   suelta núcleos reservados que se hayan quedado atascados
  trun prune             borra ya las copias de proyectos que no se usan

Instalar:
  trun setup [--no-hook] [--timeouts]   configuración, servicio y hook de agentes
  trun doctor                           diagnóstico
`

func Main(args []string) int {
	if filepath.Base(args[0]) == "trund" {
		return serveAll()
	}
	args = args[1:]
	o := client.Options{JSON: os.Getenv("TRUN_FORMAT") == "json", MaxWait: -1}
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		name, value, together := strings.Cut(args[i], "=")
		take := func() (string, bool) {
			if together {
				return value, true
			}
			if i+1 < len(args) {
				i++
				return args[i], true
			}
			return "", false
		}
		seconds := func() (time.Duration, bool) {
			v, ok := take()
			f, err := strconv.ParseFloat(v, 64)
			return time.Duration(f * float64(time.Second)), ok && err == nil && f >= 0
		}
		ok := true
		switch name {
		case "--":
			o.CommandLine = true
		case "-h", "--help":
			fmt.Print(helpText)
			return 0
		case "--version":
			if len(args) > i+1 && args[i+1] == "--completa" {
				fmt.Println("trun " + version.Full())
			} else {
				fmt.Println("trun " + version.Cuts(version.Full()))
			}
			return 0
		case "--cores":
			var v string
			if v, ok = take(); ok {
				n, err := strconv.Atoi(v)
				o.Cores, ok = n, err == nil && n > 0
			}
		case "--timeout":
			o.Timeout, ok = seconds()
			ok = ok && o.Timeout > 0
		case "--max-wait":
			o.MaxWait, ok = seconds()
		case "--host":
			o.Host, ok = take()
		case "--local":
			o.Local = true
		case "--reason":
			o.Reason, ok = take()
			o.Reason = strings.TrimSpace(o.Reason)
			ok = ok && o.Reason != ""
		case "--no-rewrite":
			o.NoRewrite = true
		case "--dry-run":
			o.DryRun = true
		case "--json":
			o.JSON = true
		case "--quiet":
			o.Quiet = true
		default:
			return usage("opción desconocida: " + args[i])
		}
		if !ok {
			return usage("valor no válido para " + name)
		}
		if o.CommandLine {
			i++
			break
		}
	}
	args = args[i:]
	if len(args) == 0 {
		if o == (client.Options{MaxWait: -1}) {
			return shortMenu()
		}
		fmt.Print(helpText)
		return client.ExitUsage
	}
	if o.Local && o.Host != "" {
		return usage("--local y --host no se pueden usar juntos")
	}
	if o.Reason != "" && !o.Local {
		return usage("--reason dice por qué se usa --local, y aquí falta --local")
	}
	if !o.CommandLine {
		if f, ok := commands[args[0]]; ok {
			return f(args[1:], o.JSON)
		}
	}
	return client.Execute(o, args)
}

func hasOthers() bool {
	r, err := client.Ask(daemon.Msg{T: "hello"})
	return err == nil && r.Others > 0
}

func usage(s string) int {
	fmt.Fprintf(os.Stderr, "trun: %s\nPrueba `trun --help`.\n", s)
	return client.ExitUsage
}

func failure(err error) int {
	fmt.Fprintln(os.Stderr, "trun:", err)
	return 1
}

var commands map[string]func([]string, bool) int

func init() {
	action := func(t, doneCh string) func([]string, bool) int {
		return func([]string, bool) int {
			if _, err := client.Ask(daemon.Msg{T: t}); err != nil {
				return failure(err)
			}
			fmt.Println(doneCh)
			return 0
		}
	}
	about := func(t, doneCh string) func([]string, bool) int {
		return func(a []string, _ bool) int {
			id, err := idOf(a)
			if err != nil {
				return usage(err.Error())
			}
			if _, err := client.Ask(daemon.Msg{T: t, ID: id}); err != nil {
				return failure(err)
			}
			fmt.Printf(doneCh+"\n", id)
			return 0
		}
	}
	commands = map[string]func([]string, bool) int{
		"status": status, "top": top, "stats": stats, "logs": logs, "tasks": tasks, "config": configure,
		"pause":    action("pause", "Cola en pausa: lo que está en marcha termina y no arranca nada nuevo."),
		"resume":   action("resume", "Cola reanudada."),
		"cancel":   cancelJob,
		"bump":     about("bump", "#%d pasa al principio de la cola."),
		"link":     linkPeers,
		"unlink":   unlink,
		"order":    order,
		"drain":    use(false),
		"undrain":  use(true),
		"unlock":   unstick,
		"prune":    clean,
		"panel":    openPanel,
		"ejecutor": executor,
		"entorno":  readEnviron,
		"setup":    install.Setup,
		"doctor":   install.Doctor,
		"instalar": install.Install,
		"hook":     func([]string, bool) int { return hook.Execute(os.Stdin, os.Stderr, hasOthers) },
		"daemon":   func([]string, bool) int { return serveAll() },
		"help":     func([]string, bool) int { fmt.Print(helpText); return 0 },
	}
}

func serveAll() int {
	if err := daemon.ServeAll(); err != nil {
		return failure(err)
	}
	return 0
}

func idOf(a []string) (int, error) {
	if len(a) == 0 {
		return 0, errors.New("falta el número del trabajo")
	}
	n, err := strconv.Atoi(strings.TrimPrefix(a[0], "#"))
	if err != nil {
		return 0, fmt.Errorf("%q no es un número de trabajo", a[0])
	}
	return n, nil
}

func toJSON(v any) int {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	_ = e.Encode(v)
	return 0
}

func tasks(_ []string, js bool) int {
	cwd, _ := os.Getwd()
	p, err := config.LoadProject(cwd)
	if err != nil {
		return failure(err)
	}
	if p == nil || len(p.Tasks) == 0 {
		fmt.Println("Este repo no define tareas en .trun.toml.")
		return 0
	}
	if js {
		return toJSON(p.Tasks)
	}
	var ns []string
	width := 0
	for n := range p.Tasks {
		ns = append(ns, n)
		width = max(width, len(n))
	}
	slices.Sort(ns)
	for _, n := range ns {
		t := p.Tasks[n]
		fmt.Printf("%-*s  %s\n%*s  %s\n", width, n, t.Summary, width, "", t.Run)
	}
	return 0
}

func configure(a []string, _ bool) int {
	switch {
	case len(a) == 0 || a[0] == "get" && len(a) == 1:
		b, err := os.ReadFile(config.Path("config.toml"))
		if os.IsNotExist(err) {
			b, err = config.Baseline(), nil
		}
		if err != nil {
			return failure(err)
		}
		fmt.Print(string(b))
		return 0
	case a[0] == "get":
		v, err := config.ValueOf(a[1])
		if err != nil {
			return failure(err)
		}
		fmt.Println(v)
		return 0
	case a[0] == "set" && len(a) == 3:
		if err := config.Set(a[1], a[2]); err != nil {
			return failure(err)
		}
		if _, err := client.Ask(daemon.Msg{T: "reload"}); err != nil {
			return failure(fmt.Errorf("guardado, pero trund no responde: %w", err))
		}
		fmt.Printf("%s = %s, ya aplicado.\n", a[1], a[2])
		if strings.HasPrefix(a[1], "limpieza.") {
			return afterCleanup()
		}
		return 0
	}
	return usage("se usa `trun config get [clave]` o `trun config set <clave> <valor>`")
}

func logs(a []string, _ bool) int {
	follow := slices.Contains(a, "-f")
	a = slices.DeleteFunc(slices.Clone(a), func(s string) bool { return s == "-f" })
	id, err := idOf(a)
	if err != nil {
		return usage(err.Error())
	}
	r, err := client.Ask(daemon.Msg{T: "job", ID: id})
	if err != nil {
		return failure(err)
	}
	if r.Job.Log == "" {
		return failure(fmt.Errorf("#%d todavía no tiene salida (%s)", id, r.Job.State))
	}
	f, err := os.Open(r.Job.Log)
	if os.IsNotExist(err) {
		return failure(fmt.Errorf("la salida de #%d ya caducó", id))
	}
	if err != nil {
		return failure(err)
	}
	defer f.Close()
	for {
		finished := !r.Job.End.IsZero() // it is looked at before copying so as not to lose the end
		if _, err := io.Copy(os.Stdout, f); err != nil || !follow || finished {
			return 0
		}
		time.Sleep(300 * time.Millisecond)
		if r, err = client.Ask(daemon.Msg{T: "job", ID: id}); err != nil {
			return failure(err)
		}
	}
}

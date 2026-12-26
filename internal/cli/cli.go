// Package cli interpreta la línea de comandos (sección 7.1).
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

const ayuda = `trun ejecuta trabajos pesados cuando hay CPU libre.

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
		return servir()
	}
	args = args[1:]
	o := cliente.Opciones{JSON: os.Getenv("TRUN_FORMAT") == "json", MaxEspera: -1}
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		nombre, valor, junto := strings.Cut(args[i], "=")
		tomar := func() (string, bool) {
			if junto {
				return valor, true
			}
			if i+1 < len(args) {
				i++
				return args[i], true
			}
			return "", false
		}
		segundos := func() (time.Duration, bool) {
			v, ok := tomar()
			f, err := strconv.ParseFloat(v, 64)
			return time.Duration(f * float64(time.Second)), ok && err == nil && f >= 0
		}
		ok := true
		switch nombre {
		case "--":
			o.Comando = true
		case "-h", "--help":
			fmt.Print(ayuda)
			return 0
		case "--version":
			if len(args) > i+1 && args[i+1] == "--completa" {
				fmt.Println("trun " + version.Completa())
			} else {
				fmt.Println("trun " + version.Corta(version.Completa()))
			}
			return 0
		case "--cores":
			var v string
			if v, ok = tomar(); ok {
				n, err := strconv.Atoi(v)
				o.Nucleos, ok = n, err == nil && n > 0
			}
		case "--timeout":
			o.Timeout, ok = segundos()
			ok = ok && o.Timeout > 0
		case "--max-wait":
			o.MaxEspera, ok = segundos()
		case "--host":
			o.Host, ok = tomar()
		case "--local":
			o.Local = true
		case "--reason":
			o.Motivo, ok = tomar()
			o.Motivo = strings.TrimSpace(o.Motivo)
			ok = ok && o.Motivo != ""
		case "--no-rewrite":
			o.SinReescrib = true
		case "--dry-run":
			o.Simular = true
		case "--json":
			o.JSON = true
		case "--quiet":
			o.Callada = true
		default:
			return uso("opción desconocida: " + args[i])
		}
		if !ok {
			return uso("valor no válido para " + nombre)
		}
		if o.Comando {
			i++
			break
		}
	}
	args = args[i:]
	if len(args) == 0 {
		if o == (cliente.Opciones{MaxEspera: -1}) {
			return menuCorto()
		}
		fmt.Print(ayuda)
		return cliente.SalidaUso
	}
	if o.Local && o.Host != "" {
		return uso("--local y --host no se pueden usar juntos")
	}
	if o.Motivo != "" && !o.Local {
		return uso("--reason dice por qué se usa --local, y aquí falta --local")
	}
	if !o.Comando {
		if f, ok := comandos[args[0]]; ok {
			return f(args[1:], o.JSON)
		}
	}
	return cliente.Ejecutar(o, args)
}

func hayOtros() bool {
	r, err := cliente.Consultar(daemon.Mensaje{T: "hello"})
	return err == nil && r.Otros > 0
}

func uso(s string) int {
	fmt.Fprintf(os.Stderr, "trun: %s\nPrueba `trun --help`.\n", s)
	return cliente.SalidaUso
}

func fallo(err error) int {
	fmt.Fprintln(os.Stderr, "trun:", err)
	return 1
}

var comandos map[string]func([]string, bool) int

func init() {
	accion := func(t, hecho string) func([]string, bool) int {
		return func([]string, bool) int {
			if _, err := cliente.Consultar(daemon.Mensaje{T: t}); err != nil {
				return fallo(err)
			}
			fmt.Println(hecho)
			return 0
		}
	}
	sobre := func(t, hecho string) func([]string, bool) int {
		return func(a []string, _ bool) int {
			id, err := idDe(a)
			if err != nil {
				return uso(err.Error())
			}
			if _, err := cliente.Consultar(daemon.Mensaje{T: t, ID: id}); err != nil {
				return fallo(err)
			}
			fmt.Printf(hecho+"\n", id)
			return 0
		}
	}
	comandos = map[string]func([]string, bool) int{
		"status": status, "top": top, "stats": stats, "logs": logs, "tasks": tareas, "config": configurar,
		"pause":    accion("pause", "Cola en pausa: lo que está en marcha termina y no arranca nada nuevo."),
		"resume":   accion("resume", "Cola reanudada."),
		"cancel":   cancelar,
		"bump":     sobre("bump", "#%d pasa al principio de la cola."),
		"link":     vincularEquipos,
		"unlink":   desvincular,
		"order":    orden,
		"drain":    usar(false),
		"undrain":  usar(true),
		"unlock":   desatascar,
		"prune":    limpiar,
		"panel":    abrirPanel,
		"ejecutor": ejecutor,
		"entorno":  leerEntorno,
		"setup":    instalar.Setup,
		"doctor":   instalar.Doctor,
		"instalar": instalar.Instalar,
		"hook":     func([]string, bool) int { return hook.Ejecutar(os.Stdin, os.Stderr, hayOtros) },
		"daemon":   func([]string, bool) int { return servir() },
		"help":     func([]string, bool) int { fmt.Print(ayuda); return 0 },
	}
}

func servir() int {
	if err := daemon.Servir(); err != nil {
		return fallo(err)
	}
	return 0
}

func idDe(a []string) (int, error) {
	if len(a) == 0 {
		return 0, errors.New("falta el número del trabajo")
	}
	n, err := strconv.Atoi(strings.TrimPrefix(a[0], "#"))
	if err != nil {
		return 0, fmt.Errorf("%q no es un número de trabajo", a[0])
	}
	return n, nil
}

func enJSON(v any) int {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	_ = e.Encode(v)
	return 0
}

func tareas(_ []string, js bool) int {
	cwd, _ := os.Getwd()
	p, err := config.CargarProyecto(cwd)
	if err != nil {
		return fallo(err)
	}
	if p == nil || len(p.Tareas) == 0 {
		fmt.Println("Este repo no define tareas en .trun.toml.")
		return 0
	}
	if js {
		return enJSON(p.Tareas)
	}
	var ns []string
	ancho := 0
	for n := range p.Tareas {
		ns = append(ns, n)
		ancho = max(ancho, len(n))
	}
	slices.Sort(ns)
	for _, n := range ns {
		t := p.Tareas[n]
		fmt.Printf("%-*s  %s\n%*s  %s\n", ancho, n, t.Descripcion, ancho, "", t.Run)
	}
	return 0
}

func configurar(a []string, _ bool) int {
	switch {
	case len(a) == 0 || a[0] == "get" && len(a) == 1:
		b, err := os.ReadFile(config.Ruta("config.toml"))
		if os.IsNotExist(err) {
			b, err = config.DePartida(), nil
		}
		if err != nil {
			return fallo(err)
		}
		fmt.Print(string(b))
		return 0
	case a[0] == "get":
		v, err := config.Valor(a[1])
		if err != nil {
			return fallo(err)
		}
		fmt.Println(v)
		return 0
	case a[0] == "set" && len(a) == 3:
		if err := config.Fijar(a[1], a[2]); err != nil {
			return fallo(err)
		}
		if _, err := cliente.Consultar(daemon.Mensaje{T: "reload"}); err != nil {
			return fallo(fmt.Errorf("guardado, pero trund no responde: %w", err))
		}
		fmt.Printf("%s = %s, ya aplicado.\n", a[1], a[2])
		if strings.HasPrefix(a[1], "limpieza.") {
			return trasLimpieza()
		}
		return 0
	}
	return uso("se usa `trun config get [clave]` o `trun config set <clave> <valor>`")
}

func logs(a []string, _ bool) int {
	seguir := slices.Contains(a, "-f")
	a = slices.DeleteFunc(slices.Clone(a), func(s string) bool { return s == "-f" })
	id, err := idDe(a)
	if err != nil {
		return uso(err.Error())
	}
	r, err := cliente.Consultar(daemon.Mensaje{T: "job", ID: id})
	if err != nil {
		return fallo(err)
	}
	if r.Trabajo.Log == "" {
		return fallo(fmt.Errorf("#%d todavía no tiene salida (%s)", id, r.Trabajo.Estado))
	}
	f, err := os.Open(r.Trabajo.Log)
	if os.IsNotExist(err) {
		return fallo(fmt.Errorf("la salida de #%d ya caducó", id))
	}
	if err != nil {
		return fallo(err)
	}
	defer f.Close()
	for {
		acabado := !r.Trabajo.Fin.IsZero() // se mira antes de copiar para no perder el final
		if _, err := io.Copy(os.Stdout, f); err != nil || !seguir || acabado {
			return 0
		}
		time.Sleep(300 * time.Millisecond)
		if r, err = cliente.Consultar(daemon.Mensaje{T: "job", ID: id}); err != nil {
			return fallo(err)
		}
	}
}

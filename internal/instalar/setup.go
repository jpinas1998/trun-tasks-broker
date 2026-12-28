// Package instalar deja trun listo en una máquina: `trun setup` (RF-60, RF-61,
// RF-77) y `trun doctor` (RF-79).
package instalar

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"trun/internal/cliente"
	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/proceso"
	"trun/internal/shell"
	"trun/internal/version"
)

// Instrucciones es el bloque para CLAUDE.md y AGENTS.md (RF-61).
const Instrucciones = `## Trabajos pesados: usa trun

En esta máquina los tests, builds y scripts pesados se lanzan con ` + "`trun`" + ` delante:
` + "`trun pytest -n auto`, `trun npm test`, `trun next build`" + `. Espera turno, ajusta los workers y
devuelve la misma salida y el mismo exit code.

- Puede tardar en empezar si hay cola: usa un timeout amplio (15 minutos o más).
- No añadas ` + "`--local` ni `--host`" + `: trun elige el equipo que tiene sitio. ` + "`--local`" + ` es solo para lo que necesita algo de
  este equipo, como un servidor en marcha, y hay que decirlo: ` + "`trun --local --reason \"usa localhost:3000\" …`" + `.
- En tus scripts, pon ` + "`trun`" + ` delante de cada comando pesado, no del script entero.
- Exit 75: no llegó a ejecutarse (cola agotada o ningún equipo disponible); lee el motivo antes de reintentar.
- Exit 76: se cortó a mitad en otro equipo y no se sabe si terminó; compruébalo antes de repetirlo.
- La línea ` + "`[trun] ■`" + ` del final resume el resultado y los fallos con su fichero y línea.
- No lo uses para servidores de desarrollo ni modos watch.
`

func Setup(args []string, _ bool) int {
	conHook, timeouts := true, false
	for _, a := range args {
		switch a {
		case "--no-hook":
			conHook = false
		case "--timeouts":
			timeouts = true
		default:
			fmt.Fprintf(os.Stderr, "trun: opción desconocida de setup: %s\n", a)
			return cliente.SalidaUso
		}
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.Abs(exe)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "trun:", err)
		return 1
	}
	fallos := 0
	paso := func(what string, f func() (string, error)) {
		if d, err := f(); err != nil {
			fallos++
			fmt.Printf("✖ %s: %v\n", what, err)
		} else {
			fmt.Printf("✔ %s: %s\n", what, d)
		}
	}
	paso("Configuración", crearConfig)
	paso("Servicio", func() (string, error) { return servicio(exe) })
	if runtime.GOOS == "linux" {
		paso("Sin sesión abierta", seguirSinSesion)
	}
	if conHook {
		for _, c := range carpetasClaude(os.Environ(), true) {
			paso("Hook de Claude Code", func() (string, error) { return PonerHook(filepath.Join(c, ajustes), exe+" hook", timeouts) })
		}
	}
	paso("Instrucciones para agentes", func() (string, error) {
		r := config.Ruta("AGENTS.md")
		return "cópialas de " + r + " a tu CLAUDE.md y a tu AGENTS.md", os.WriteFile(r, []byte(Instrucciones), 0o644)
	})
	if fallos > 0 {
		return 1
	}
	fmt.Println("\nListo. `trun doctor` revisa la instalación y `trun top` enseña lo que se ejecuta.")
	return 0
}

func crearConfig() (string, error) {
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return "", err
	}
	r := config.Ruta("config.toml")
	if _, err := os.Stat(r); err == nil {
		_, err := config.Cargar()
		return r + " (ya existía, no se toca)", err
	}
	return r, config.EscribirAtomico(r, config.DePartida(), 0o600)
}

// SinServicio permite probar setup sin registrar nada en el sistema.
const SinServicio = "TRUN_SIN_SERVICIO"

func servicio(exe string) (string, error) {
	if os.Getenv(SinServicio) != "" {
		return "omitido", nil
	}
	ruta := cliente.RutaServicio()
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		return "", err
	}
	// Se para el que hubiera para que arranque la versión recién instalada.
	_, _ = cliente.Consultar(daemon.Mensaje{T: "stop"})
	contenido, ordenes := unidadSystemd(exe), [][]string{{"systemctl", "--user", "daemon-reload"}, {"systemctl", "--user", "enable", "--now", "trund"}}
	if runtime.GOOS == "darwin" {
		dominio := "gui/" + strconv.Itoa(os.Getuid())
		contenido = plist(exe)
		_ = exec.Command("launchctl", "bootout", dominio+"/"+cliente.Servicio).Run()
		time.Sleep(300 * time.Millisecond)
		ordenes = [][]string{{"launchctl", "bootstrap", dominio, ruta}}
	}
	if err := config.EscribirAtomico(ruta, []byte(contenido), 0o644); err != nil {
		return "", err
	}
	for _, o := range ordenes {
		if s, err := exec.Command(o[0], o[1:]...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%s: %s", strings.Join(o, " "), strings.TrimSpace(string(s)))
		}
	}
	for range 50 {
		if r, err := cliente.Consultar(daemon.Mensaje{T: "status"}); err == nil {
			return fmt.Sprintf("trund %s en marcha (PID %d); arranca solo", version.Corta(r.Todo.Version), r.Todo.PID), nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", errors.New("se registró, pero trund no responde")
}

func escaparXML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func plist(exe string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>%s</string>
	<key>ProgramArguments</key><array><string>%s</string><string>daemon</string></array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
	<key>ProcessType</key><string>Interactive</string>
	<key>EnvironmentVariables</key><dict><key>PATH</key><string>%s</string></dict>
	<key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, cliente.Servicio, escaparXML(exe), escaparXML(os.Getenv("PATH")), escaparXML(config.Ruta("daemon.err")))
}

func unidadSystemd(exe string) string {
	return fmt.Sprintf(`[Unit]
Description=trund: reparto de trabajos pesados

[Service]
ExecStart="%s" daemon
Environment="PATH=%s"
Restart=on-failure

[Install]
WantedBy=default.target
`, exe, os.Getenv("PATH"))
}

const ajustes = "settings.json"

// carpetasClaude son las de Claude Code que usa este equipo: la de siempre y la que diga el
// terminal de la persona (0004, R-16). Solo las que existen; con alguna, si no hay ninguna,
// la que tocaría crear.
func carpetasClaude(env []string, alguna bool) (r []string) {
	suya := proceso.Valor(env, "CLAUDE_CONFIG_DIR")
	h := proceso.Valor(env, "HOME")
	if h == "" {
		h, _ = os.UserHomeDir()
	}
	for _, c := range []string{suya, filepath.Join(h, ".claude")} {
		if st, err := os.Stat(c); c != "" && err == nil && st.IsDir() && !slices.ContainsFunc(r, func(o string) bool {
			x, err := os.Stat(o)
			return err == nil && os.SameFile(st, x)
		}) {
			r = append(r, c)
		}
	}
	if r == nil && alguna {
		return []string{cmp.Or(suya, filepath.Join(h, ".claude"))}
	}
	return r
}

func init() {
	daemon.Instalacion = func(env []string) (arranque, sinSesion string, c daemon.Claude) {
		if _, err := os.Stat(cliente.RutaServicio()); err == nil && os.Getenv(SinServicio) == "" {
			arranque = "solo"
		}
		for _, d := range carpetasClaude(env, false) {
			c.Carpetas++
			if hookPuesto(d) != "" {
				c.Con++
			}
		}
		return arranque, OrdenLinger(), c
	}
	daemon.PonerAviso = func(env []string, si bool) error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		var mal []error // que una carpeta falle no deja a las demás sin él
		for _, d := range carpetasClaude(env, false) {
			r := filepath.Join(d, ajustes)
			if si {
				_, err = PonerHook(r, exe+" hook", false)
			} else {
				err = QuitarHook(r)
			}
			mal = append(mal, err)
		}
		return errors.Join(mal...)
	}
}

// leerAjustes da el settings.json de Claude Code; uno que falta o está vacío es «{}».
func leerAjustes(ruta string) (s string, habia bool, err error) {
	b, err := os.ReadFile(ruta)
	if err != nil && !os.IsNotExist(err) {
		return "", false, err
	}
	habia = err == nil
	if len(strings.TrimSpace(string(b))) == 0 {
		return "{}", habia, nil
	}
	if !json.Valid(b) || !gjson.ParseBytes(b).IsObject() {
		return "", habia, fmt.Errorf("%s no es un JSON válido; no se toca", ruta)
	}
	return string(b), habia, nil
}

// escribirAjustes guarda antes una copia de lo que había.
func escribirAjustes(ruta, s string, habia bool) (nota string, err error) {
	var sal strings.Builder
	if err := indentar(&sal, s); err != nil {
		return "", err
	}
	modo := os.FileMode(0o600)
	if habia {
		if st, err := os.Stat(ruta); err == nil {
			modo = st.Mode().Perm()
		}
		b, err := os.ReadFile(ruta)
		if err != nil {
			return "", err
		}
		copia := ruta + ".bak-trun-" + time.Now().Format("20060102-150405.000")
		if err := os.WriteFile(copia, b, modo); err != nil {
			return "", err
		}
		nota = "; copia de seguridad en " + copia
	} else if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		return "", err
	}
	return nota, config.EscribirAtomico(ruta, []byte(sal.String()), modo)
}

// deTrun reconoce el aviso de trun entre los demás.
func deTrun(orden string) bool {
	bin, ok := strings.CutSuffix(orden, " hook")
	return ok && filepath.Base(strings.Trim(bin, `'"`)) == "trun"
}

// QuitarHook deja settings.json como si trun no hubiera estado.
func QuitarHook(ruta string) error {
	s, habia, err := leerAjustes(ruta)
	if err != nil || !habia {
		return err
	}
	const donde = "hooks.PreToolUse"
	before := s
	gs := gjson.Get(s, donde).Array()
	for i := len(gs) - 1; i >= 0; i-- { // del final al principio: así no se mueven los que faltan
		hs, quitados := gs[i].Get("hooks").Array(), 0
		for j := len(hs) - 1; j >= 0; j-- {
			if deTrun(hs[j].Get("command").String()) {
				if s, err = sjson.Delete(s, fmt.Sprintf("%s.%d.hooks.%d", donde, i, j)); err != nil {
					return err
				}
				quitados++
			}
		}
		if quitados > 0 && quitados == len(hs) {
			if s, err = sjson.Delete(s, fmt.Sprintf("%s.%d", donde, i)); err != nil {
				return err
			}
		}
	}
	if s == before {
		return nil
	}
	for _, k := range []string{donde, "hooks"} {
		if v := gjson.Get(s, k); v.Exists() && len(v.Array()) == 0 || v.IsObject() && len(v.Map()) == 0 {
			if s, err = sjson.Delete(s, k); err != nil {
				return err
			}
		}
	}
	_, err = escribirAjustes(ruta, s, true)
	return err
}

// PonerHook añade el hook a settings.json conservando el orden y el resto de
// hooks, y deja una copia de seguridad si cambia algo (RF-60).
func PonerHook(ruta, orden string, timeouts bool) (string, error) {
	partes := strings.TrimSuffix(orden, " hook")
	orden = shell.Citar(partes) + " hook"
	before, habia, err := leerAjustes(ruta)
	if err != nil {
		return "", err
	}
	s := before
	puesto := false
	gjson.Get(s, "hooks.PreToolUse").ForEach(func(i, group gjson.Result) bool {
		group.Get("hooks").ForEach(func(j, h gjson.Result) bool {
			if c := h.Get("command").String(); deTrun(c) {
				puesto = true
				if c != orden {
					s, _ = sjson.Set(s, fmt.Sprintf("hooks.PreToolUse.%d.hooks.%d.command", i.Int(), j.Int()), orden)
				}
			}
			return true
		})
		return true
	})
	if !puesto {
		s, err = sjson.Set(s, "hooks.PreToolUse.-1", map[string]any{"matcher": "Bash",
			"hooks": []any{map[string]any{"type": "command", "command": orden}}})
		if err != nil {
			return "", err
		}
	}
	if timeouts {
		s, _ = sjson.Set(s, "env.BASH_DEFAULT_TIMEOUT_MS", "900000")
		s, _ = sjson.Set(s, "env.BASH_MAX_TIMEOUT_MS", "3600000")
	}
	if s == before {
		return "ya estaba en " + ruta, nil
	}
	nota, err := escribirAjustes(ruta, s, habia)
	return "instalado en " + ruta + nota, err
}

func indentar(w *strings.Builder, s string) error {
	var crudo json.RawMessage
	if err := json.Unmarshal([]byte(s), &crudo); err != nil {
		return err
	}
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	return e.Encode(crudo)
}

// hookPuesto dice qué orden de trun hay en una carpeta de Claude Code.
func hookPuesto(carpeta string) string {
	b, _ := os.ReadFile(filepath.Join(carpeta, ajustes))
	for _, h := range gjson.GetBytes(b, "hooks.PreToolUse.#.hooks.#.command").Array() {
		for _, c := range h.Array() {
			if deTrun(c.String()) {
				return c.String()
			}
		}
	}
	return ""
}

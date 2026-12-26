// Package hook implementa el hook PreToolUse de Claude Code (RF-58, RF-59).
package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"trun/internal/config"
	"trun/internal/perfil"
	"trun/internal/shell"
)

// Revisar devuelve el comando corregido si contiene algún segmento pesado que
// no pasa por trun.
func Revisar(cmd string, rs []perfil.Regla, cwd string) (corregido string, bloquear bool) {
	var puntos []int
	for _, s := range shell.Segmentos(cmd) {
		_, w := perfil.Asignaciones(s.Palabras)
		if len(w) == 0 || filepath.Base(w[0]) == "trun" {
			continue
		}
		if perfil.Clasificar(rs, w, cwd).Pesado {
			puntos = append(puntos, s.Inicio)
		}
	}
	if len(puntos) == 0 {
		return cmd, false
	}
	// Los segmentos anidados se registran antes que el que los contiene.
	var b strings.Builder
	for i := 0; i < len(cmd); i++ {
		for _, p := range puntos {
			if p == i {
				b.WriteString("trun ")
			}
		}
		b.WriteByte(cmd[i])
	}
	return b.String(), true
}

// conValor son las opciones de trun que llevan su valor en la palabra siguiente.
var conValor = []string{"--cores", "--timeout", "--max-wait", "--host", "--reason"}

// SinMotivo dice si el comando lanza algún trabajo con --local y no explica por qué (RF-08).
func SinMotivo(cmd string) bool {
	for _, s := range shell.Segmentos(cmd) {
		_, w := perfil.Asignaciones(s.Palabras)
		for _, k := range perfil.Envoltorios(w) {
			if k < len(w) && filepath.Base(w[k]) == "trun" && soloLocal(w[k+1:]) {
				return true
			}
		}
	}
	return false
}

func soloLocal(ops []string) bool {
	local, motivo := false, false
	for i := 0; i < len(ops) && strings.HasPrefix(ops[i], "-") && ops[i] != "--"; i++ {
		n, v, junto := strings.Cut(ops[i], "=")
		if !junto && slices.Contains(conValor, n) && i+1 < len(ops) {
			i++
			v = ops[i]
		}
		local = local || n == "--local"
		motivo = motivo || n == "--reason" && strings.TrimSpace(v) != ""
	}
	return local && !motivo
}

const mensajeLocal = `Bloqueado por trun: --local deja el trabajo en este equipo aunque otro esté libre.
Quítalo y trun elegirá el equipo; si algo no puede salir de aquí, ya se queda solo.
Si necesita algo de este equipo, como un servidor en marcha, di qué:

    trun --local --reason "usa el servidor de localhost:3000" <comando>
`

func Mensaje(corregido string) string {
	return fmt.Sprintf(`Bloqueado por trun: en esta máquina los tests, builds y scripts pesados se ejecutan
a través del broker de CPU. Vuelve a lanzar el comando con el prefijo `+"`trun`"+`:

    %s

trun espera turno, ajusta los workers y devuelve la salida y el exit code reales.
Puede tardar en empezar si hay otros trabajos en cola: usa un timeout amplio.
No añadas --local ni --host: trun elige el equipo que tiene sitio. --local es solo para lo que
necesita algo de este equipo, como un servidor en marcha. En tus scripts, pon `+"`trun`"+` delante de
cada comando pesado, no del script entero.
`, strings.ReplaceAll(corregido, "\n", "\n    "))
}

// Ejecutar lee el evento por stdin y devuelve el exit code. Cualquier fallo
// propio deja pasar el comando: trun nunca debe impedir trabajar (7.2). hayOtros dice si hay
// más equipos vinculados: sin ellos, --local no quita nada.
func Ejecutar(entrada io.Reader, stderr io.Writer, hayOtros func() bool) (codigo int) {
	defer func() {
		if recover() != nil {
			codigo = 0
		}
	}()
	var ev struct {
		Tool  string `json:"tool_name"`
		Cwd   string `json:"cwd"`
		Input struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	}
	if json.NewDecoder(entrada).Decode(&ev) != nil || ev.Tool != "Bash" || ev.Input.Command == "" {
		return 0
	}
	g, _ := config.Cargar()
	var p *config.Proyecto
	if ev.Cwd != "" {
		p, _ = config.CargarProyecto(ev.Cwd)
	}
	c, si := Revisar(ev.Input.Command, perfil.Reglas(g, p), ev.Cwd)
	if si {
		fmt.Fprint(stderr, Mensaje(c))
		codigo = 2
	}
	if SinMotivo(ev.Input.Command) && hayOtros() {
		if si {
			fmt.Fprintln(stderr)
		}
		fmt.Fprint(stderr, mensajeLocal)
		codigo = 2
	}
	return codigo
}

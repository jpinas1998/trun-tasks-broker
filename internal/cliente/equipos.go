package cliente

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/term"

	"trun/internal/daemon"
	"trun/internal/vincular"
)

// Persona dice si hay alguien delante: un terminal de verdad y ningún agente (0002, R-6).
func Persona() bool {
	return origen() == "terminal" && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

// abrir conecta con trund y lo arranca si hace falta.
func abrir() (*Conexion, error) {
	c, err := marcar()
	if err == nil {
		return c, nil
	}
	if err := arrancar(); err != nil {
		return nil, err
	}
	for limite := time.Now().Add(paciencia); time.Now().Before(limite); {
		time.Sleep(20 * time.Millisecond)
		if c, err = marcar(); err == nil {
			return c, nil
		}
	}
	return nil, err
}

// Accion pide algo sobre los equipos y deja la respuesta en res, si no es nil.
func Accion(nombre string, cuerpo, res any) error {
	return pedirPasos(context.Background(), daemon.Mensaje{T: "accion", Accion: nombre}, cuerpo, res, nil)
}

// Vincular une los equipos elegidos. Cancelar ctx deja los que ya estuvieran.
func Vincular(ctx context.Context, ids []string, progreso func(vincular.Paso)) (r []vincular.Paso, err error) {
	return r, pedirPasos(ctx, daemon.Mensaje{T: "link"}, daemon.Eleccion{IDs: ids}, &r, progreso)
}

func pedirPasos(ctx context.Context, m daemon.Mensaje, cuerpo, res any, progreso func(vincular.Paso)) error {
	c, err := abrir()
	if err != nil {
		return fmt.Errorf("trund no responde: %w", err)
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	if cuerpo != nil {
		if m.Cuerpo, err = json.Marshal(cuerpo); err != nil {
			return err
		}
	}
	m.Persona = Persona()
	if progreso == nil {
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	}
	if err := c.Enviar(m); err != nil {
		return err
	}
	for {
		r, err := c.Recibir()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		switch r.T {
		case "step":
			if progreso != nil && r.Paso != nil {
				progreso(*r.Paso)
			}
		case "ok":
			if res == nil || len(r.Cuerpo) == 0 {
				return nil
			}
			return json.Unmarshal(r.Cuerpo, res)
		case "error":
			return errors.New(r.Error)
		}
	}
}

// Avisar cuenta, tras un trabajo, lo que espera a una persona. Se contesta con `trun`.
func Avisar(avisos []vincular.Notice) {
	for _, a := range avisos {
		fmt.Fprintf(os.Stderr, "[trun] ⚠ %s %s\n", TextoAviso(a), QueHacer(a))
	}
}

// QueHacer dice cómo se contesta a un aviso desde el terminal.
func QueHacer(a vincular.Notice) string {
	return map[string]string{vincular.AvisoSolicitud: "Escribe `trun` para contestar.",
		vincular.AvisoVinculado:    "Escribe `trun` para dejar de verlo o deshacerlo.",
		vincular.AvisoDesvinculado: "Escribe `trun` para dejar de verlo."}[a.Tipo]
}

// TextoAviso dice con palabras qué ha pasado.
func TextoAviso(a vincular.Notice) string {
	switch a.Tipo {
	case vincular.AvisoSolicitud:
		return fmt.Sprintf("«%s», de tu cuenta, quiere vincularse con este equipo.", a.Quien)
	case vincular.AvisoVinculado:
		return fmt.Sprintf("«%s» vinculó este equipo con los suyos el %s.", a.Quien, time.UnixMilli(a.When).Format("2/1 a las 15:04"))
	case vincular.AvisoDesvinculado:
		return "Desvincularon este equipo desde otro de los tuyos: se queda solo, con sus ajustes."
	}
	return ""
}

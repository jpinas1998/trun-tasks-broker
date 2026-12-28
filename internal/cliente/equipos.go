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
func Person() bool {
	return origen() == "terminal" && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

// abrir conecta con trund y lo arranca si hace falta.
func abrir() (*Connection, error) {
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
func Action(nombre string, cuerpo, res any) error {
	return pedirPasos(context.Background(), daemon.Msg{T: "accion", Action: nombre}, cuerpo, res, nil)
}

// Vincular une los equipos elegidos. Cancelar ctx deja los que ya estuvieran.
func Link(ctx context.Context, ids []string, progreso func(vincular.Step)) (r []vincular.Step, err error) {
	return r, pedirPasos(ctx, daemon.Msg{T: "link"}, daemon.Choice{IDs: ids}, &r, progreso)
}

func pedirPasos(ctx context.Context, m daemon.Msg, cuerpo, res any, progreso func(vincular.Step)) error {
	c, err := abrir()
	if err != nil {
		return fmt.Errorf("trund no responde: %w", err)
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	if cuerpo != nil {
		if m.Body, err = json.Marshal(cuerpo); err != nil {
			return err
		}
	}
	m.Person = Person()
	if progreso == nil {
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	}
	if err := c.Send(m); err != nil {
		return err
	}
	for {
		r, err := c.Receive()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		switch r.T {
		case "step":
			if progreso != nil && r.Step != nil {
				progreso(*r.Step)
			}
		case "ok":
			if res == nil || len(r.Body) == 0 {
				return nil
			}
			return json.Unmarshal(r.Body, res)
		case "error":
			return errors.New(r.Error)
		}
	}
}

// Avisar cuenta, tras un trabajo, lo que espera a una persona. Se contesta con `trun`.
func Warn(avisos []vincular.Notice) {
	for _, a := range avisos {
		fmt.Fprintf(os.Stderr, "[trun] ⚠ %s %s\n", NoticeText(a), WhatToDo(a))
	}
}

// QueHacer dice cómo se contesta a un aviso desde el terminal.
func WhatToDo(a vincular.Notice) string {
	return map[string]string{vincular.NoticeRequest: "Escribe `trun` para contestar.",
		vincular.NoticeLinked:   "Escribe `trun` para dejar de verlo o deshacerlo.",
		vincular.NoticeUnlinked: "Escribe `trun` para dejar de verlo."}[a.Kind]
}

// TextoAviso dice con palabras qué ha pasado.
func NoticeText(a vincular.Notice) string {
	switch a.Kind {
	case vincular.NoticeRequest:
		return fmt.Sprintf("«%s», de tu cuenta, quiere vincularse con este equipo.", a.Who)
	case vincular.NoticeLinked:
		return fmt.Sprintf("«%s» vinculó este equipo con los suyos el %s.", a.Who, time.UnixMilli(a.When).Format("2/1 a las 15:04"))
	case vincular.NoticeUnlinked:
		return "Desvincularon este equipo desde otro de los tuyos: se queda solo, con sus ajustes."
	}
	return ""
}

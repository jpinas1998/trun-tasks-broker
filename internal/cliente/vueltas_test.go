package cliente

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/perfil"
	"trun/internal/remoto"
	"trun/internal/resultado"
)

func res(ok, mal, om int, fallos ...string) *resultado.Resumen {
	r := &resultado.Resumen{OK: ok, Fallidos: mal, Omitidos: om}
	for _, f := range fallos {
		r.Fallos = append(r.Fallos, resultado.Fallo{Fichero: "t.py", Test: f})
	}
	return r
}

func una(estado string, r *resultado.Resumen) *pasada {
	p := &pasada{estado: estado, res: r, adm: daemon.Mensaje{Machine: "nuc"}}
	if estado == "fallido" {
		p.cod = 1
	}
	return p
}

// R-20 y R-27: cuándo lo de aquí es mejor que lo de allí, y cuándo no se puede saber.
func TestMejorAqui(t *testing.T) {
	e := &ejecucion{clase: perfil.Clase{Regla: perfil.Regla{Name: perfil.Test}}}
	con := func(p *pasada, cod int, huella string) *pasada { p.cod, p.huella = cod, huella; return p }
	for n, c := range map[string]struct {
		alli, aqui *pasada
		mejor      bool
		sabe       bool
	}{
		"allí falla y aquí pasa":            {una("fallido", res(1, 1, 0, "a")), una("ok", res(2, 0, 0)), true, true},
		"fallan los mismos":                 {una("fallido", res(1, 2, 0, "a", "b")), una("fallido", res(1, 2, 0, "b", "a")), false, true},
		"tantos, pero otros":                {una("fallido", res(1, 1, 0, "a")), una("fallido", res(1, 1, 0, "b")), true, true},
		"allí uno más":                      {una("fallido", res(1, 2, 0, "a", "b")), una("fallido", res(2, 1, 0, "b")), true, true},
		"aquí uno más":                      {una("fallido", res(1, 1, 0, "a")), una("fallido", res(1, 2, 0, "a", "b")), false, true},
		"sin nombres, por número":           {una("fallido", res(0, 200, 0)), una("fallido", res(199, 1, 0)), true, true},
		"allí no cargan y aquí falla uno":   {una("fallido", nil), una("fallido", res(4, 1, 0, "a")), true, true},
		"allí falla uno y aquí no cargan":   {una("fallido", res(4, 1, 0, "a")), una("fallido", nil), false, false},
		"sin analizador, lo mismo":          {con(una("fallido", nil), 1, "x"), con(una("fallido", nil), 1, "x"), false, true},
		"sin analizador, otra salida":       {con(una("fallido", nil), 1, "x"), con(una("fallido", nil), 1, "y"), false, false},
		"sin analizador, otro código":       {con(una("fallido", nil), 2, "x"), con(una("fallido", nil), 1, "x"), false, false},
		"verde en los dos, mismos omitidos": {una("ok", res(5, 0, 33)), una("ok", res(5, 0, 33)), false, true},
		"aquí se omiten menos":              {una("ok", res(5, 0, 33)), una("ok", res(38, 0, 0)), true, true},
		"aquí se omiten más":                {una("ok", res(5, 0, 3)), una("ok", res(4, 0, 4)), false, true},
		"allí ninguno, aquí ninguno":        {una("ok", res(0, 0, 0)), una("ok", res(0, 0, 0)), false, true},
		"allí ninguno, aquí sí":             {una("ok", res(0, 0, 0)), una("ok", res(3, 0, 0)), true, true},
		"verde allí y rojo aquí":            {una("ok", res(5, 0, 1)), una("fallido", res(5, 1, 0, "a")), true, true},
	} {
		if m, s, q := e.mejorAqui(c.alli, c.aqui); m != c.mejor || s != c.sabe || q != "" {
			t.Errorf("%s: mejor %v, sabe %v, queda %q", n, m, s, q)
		}
	}
}

// R-20: qué fallos de otro equipo valen solo para ese comando y cuáles para todo el runner.
func TestSoloEse(t *testing.T) {
	for _, c := range []struct {
		runner string
		r      *resultado.Resumen
		only   bool
	}{
		{"playwright", nil, true}, {"vitest", nil, true}, {"django", nil, true}, {"vitest", res(0, 0, 0), true},
		{"vitest", res(5, 1, 0, "a"), false}, {"django", res(5, 1, 0, "a"), false}, {"flutter", nil, false}, {"next", nil, false},
	} {
		if s := soloEse(c.runner, c.r); s != c.only {
			t.Errorf("%s %+v: %v", c.runner, c.r, s)
		}
	}
}

// R-8: con una variable de `se_quedan`, en el comando o en el terminal, no sale.
func TestUsaDeAqui(t *testing.T) {
	for _, c := range []struct {
		terminal, comando string
		usa               bool
	}{
		{"", "manage.py test", false}, {"1", "manage.py test", true}, {"0", "manage.py test", false}, {"False", "manage.py test", false},
		{"", "CON_BASE=1 manage.py test", true}, {"", "env CON_BASE=1 manage.py test", true}, {"1", "CON_BASE=0 manage.py test", false}, {"1", "CON_BASE= manage.py test", false},
		{"", "NO_CON_BASE=1 manage.py test", false}, {"", "manage.py test con_base CON_BASE", false},
	} {
		t.Setenv("CON_BASE", c.terminal)
		if v := usaDeAqui([]string{"OTRA", "CON_BASE"}, strings.Fields(c.comando)); (v == "CON_BASE") != c.usa {
			t.Errorf("%+v: %q", c, v)
		}
	}
	t.Setenv("CON_BASE", "")
	if usaDeAqui([]string{"CON_BASE"}, []string{"bash", "-c", "cd x; export CON_BASE='1'; manage.py test"}) == "" {
		t.Error("dentro de un sh -c")
	}
}

// La línea que se propone se puede pegar tal cual en .trun.toml, esté donde esté.
func TestLineaPropuesta(t *testing.T) {
	raiz := t.TempDir()
	_ = os.Mkdir(filepath.Join(raiz, "web"), 0o755)
	e := &ejecucion{raiz: resuelta(raiz), proy: &config.Project{Raiz: filepath.Join(raiz, "web")}}
	var v struct{ Incluir []string }
	l := e.enToml([]string{"web/.env.test", `web/con "comillas"`, ".env"})
	if _, err := toml.Decode("incluir = "+l, &v); err != nil || !slices.Equal(v.Incluir, []string{".env.test", `con "comillas"`, "../.env"}) {
		t.Errorf("%s: %q %v", l, v.Incluir, err)
	}
}

// Qué basta para no fiarse de lo que salió allí.
func TestDuda(t *testing.T) {
	prueba := func(nombre string, repite, conocidas bool) *ejecucion {
		return &ejecucion{repite: repite, conocidas: conocidas, salidas: []string{".next"}, clase: perfil.Clase{Regla: perfil.Regla{Name: nombre}}}
	}
	con := func(p *pasada, est daemon.Estreno, f remoto.End) *pasada { p.adm.Estreno, p.rem = &est, f; return p }
	estrenado := daemon.Estreno{Pasado: true, Omitidos: 3}
	for n, c := range map[string]struct {
		e    *ejecucion
		p    *pasada
		duda bool
	}{
		"falla sin estrenar":       {prueba("test", true, false), con(una("fallido", res(0, 1, 0)), daemon.Estreno{}, remoto.End{}), true},
		"falla estrenado":          {prueba("test", true, false), con(una("fallido", res(0, 1, 0)), estrenado, remoto.End{}), false},
		"pasa sin estrenar":        {prueba("test", true, false), con(una("ok", res(1, 0, 0)), daemon.Estreno{}, remoto.End{}), false},
		"los omitidos de siempre":  {prueba("test", true, false), con(una("ok", res(1, 0, 3)), estrenado, remoto.End{}), false},
		"uno más":                  {prueba("test", true, false), con(una("ok", res(1, 0, 4)), estrenado, remoto.End{}), true},
		"ninguno":                  {prueba("test", true, false), con(una("ok", res(0, 0, 0)), estrenado, remoto.End{}), true},
		"un script no se repite":   {prueba("script", false, false), con(una("fallido", nil), daemon.Estreno{}, remoto.End{}), false},
		"build bien":               {prueba("build", true, true), con(una("ok", nil), daemon.Estreno{}, remoto.End{Ignorados: []string{".next/"}}), false},
		"build sin su carpeta":     {prueba("build", true, true), con(una("ok", nil), estrenado, remoto.End{StillMissing: []string{".next"}}), true},
		"build con otra carpeta":   {prueba("build", true, true), con(una("ok", nil), estrenado, remoto.End{Ignorados: []string{"fuera/"}}), true},
		"build con lo que declara": {prueba("build", true, false), con(una("ok", nil), estrenado, remoto.End{Ignorados: []string{"fuera/"}}), false},
	} {
		c.e.s = NuevaSalida(false, true)
		if d := c.e.duda(c.p); (d != "") != c.duda {
			t.Errorf("%s: %q", n, d)
		}
	}
}

// R-31: la salida guardada sale en orden y por su canal; si es enorme, en directo.
func TestSalidaGuardada(t *testing.T) {
	var todo, o, e bytes.Buffer
	g := &guardada{}
	sal, mal := g.canal(&dos{&o, &todo}), g.canal(&dos{&e, &todo})
	for _, x := range []string{"1", "2", "3"} {
		sal.Write([]byte("o" + x))
		mal.Write([]byte("e" + x))
	}
	if todo.Len() != 0 {
		t.Fatal("se ha visto antes de tiempo")
	}
	g.ver()
	sal.Write([]byte("fin"))
	if todo.String() != "o1e1o2e2o3e3fin" || o.String() != "o1o2o3fin" || e.String() != "e1e2e3" {
		t.Errorf("%q %q %q", todo.String(), o.String(), e.String())
	}
	g.ver()
	(*guardada)(nil).ver()
	todo.Reset()
	g = &guardada{}
	sal = g.canal(&todo)
	mega := []byte(strings.Repeat("x", 1<<20))
	avisos := 0
	g.alLlenar = func() { avisos++ }
	for range 40 {
		sal.Write(mega)
	}
	if avisos != 1 {
		t.Errorf("se dice una vez que se suelta: %d", avisos)
	}
	if todo.Len() != 40<<20 {
		t.Errorf("con más de %d MB hay que soltarla: %d", maxGuardada>>20, todo.Len()>>20)
	}
}

type dos struct{ a, b *bytes.Buffer }

func (d *dos) Write(b []byte) (int, error) { d.a.Write(b); return d.b.Write(b) }

// R-18: lo que vuelve no se nombra como ausente.
func TestQuedaron(t *testing.T) {
	e := &ejecucion{salidas: []string{".next", "out/*.js"}, informes: []string{"r.xml", "coverage/"}}
	p := &pasada{rem: remoto.End{Cambiados: []string{"src/a.ts"}, Nuevos: []string{"r.xml", "snap/", "coverage/x"}, Ignorados: []string{".next/", "out/a.js", "fuera/"}}}
	if r := p.quedaron(e, false); !slices.Equal(r, []string{"src/a.ts", "snap"}) {
		t.Error(r)
	}
	if r := p.quedaron(e, true); !slices.Equal(r, []string{"src/a.ts", "snap", "fuera"}) {
		t.Error(r)
	}
}

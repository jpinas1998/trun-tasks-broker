package daemon

import (
	"testing"
	"time"

	"trun/internal/plan"
)

func TestSabe(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	ahora := time.Now()
	s := leerSabe()
	p := &Pedido{Proyecto: "web", Huella: "h1", Runner: "pytest"}
	if s.estreno(p).Pasado {
		t.Error("recién estrenado no ha pasado nada")
	}
	s.apuntar(Apunte{Proyecto: "web", Huella: "h1", Runner: "pytest", Bueno: true, Omitidos: 3}, ahora)
	if e := s.estreno(p); !e.Pasado || e.Omitidos != 3 {
		t.Errorf("%+v", e)
	}
	otro := &Pedido{Proyecto: "web", Huella: "h2", Runner: "pytest"}
	if s.estreno(otro).Pasado {
		t.Error("otro comando del mismo runner no está estrenado")
	}
	// Que pasen otros no dice nada de este, ni la batería entera.
	s.apuntar(Apunte{Proyecto: "web", Huella: "h3", Runner: "pytest", Bueno: true}, ahora)
	if s.estreno(otro).Pasado || s.estreno(&Pedido{Proyecto: "api", Huella: "h1", Runner: "pytest"}).Pasado {
		t.Error("solo cuenta ese comando en ese proyecto")
	}
	// La de un solo comando no toca lo que se sabe de los demás, y caben varias.
	for _, h := range []string{"x1", "x2", "x1"} {
		s.apuntar(Apunte{Proyecto: "web", Huella: h, Runner: "pytest", Marca: &plan.Marca{Proyecto: "web", Huella: h, Solo: true, Runner: "pytest"}}, ahora)
	}
	if !s.estreno(p).Pasado || len(s.Marcas) != 2 {
		t.Errorf("%+v", s.Marcas)
	}
	// Una marca borra lo que se sabía de ese runner, caduca en un día y se guarda en disco.
	s.apuntar(Apunte{Proyecto: "web", Runner: "pytest", Marca: &plan.Marca{Proyecto: "web", Runner: "pytest", Motivo: "falla"}}, ahora)
	s.apuntar(Apunte{Proyecto: "web", Marca: &plan.Marca{Proyecto: "web", Falta: "flutter", Motivo: "no tiene flutter"}}, ahora)
	if s.estreno(p).Pasado {
		t.Error("tras una marca, la próxima cuenta como la primera")
	}
	if err := s.guardar(ahora); err != nil {
		t.Fatal(err)
	}
	if s = leerSabe(); len(s.Marcas) != 2 {
		t.Fatalf("%+v", s.Marcas)
	}
	if err := s.guardar(ahora.Add(25 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(s.Marcas) != 1 || s.Marcas[0].Falta != "flutter" {
		t.Errorf("pasado un día solo queda lo que falta: %+v", s.Marcas)
	}
	s.apuntar(Apunte{Proyecto: "web", Marca: &plan.Marca{Proyecto: "web", Motivo: "no se instalan las dependencias"}}, ahora)
	s.apuntar(Apunte{Proyecto: "web", Instalo: true}, ahora)
	if len(s.Marcas) != 1 || s.Marcas[0].Falta != "flutter" {
		t.Errorf("si se instalan, deja de estar marcado por eso: %+v", s.Marcas)
	}
	s.probar("web")
	if len(s.Marcas) != 0 {
		t.Error("«Volver a probar» quita las marcas del proyecto")
	}
	// Lo que los equipos no anuncian nadie sabe cuándo aparece: la marca dura un día, o hasta
	// que un comando que lo usa pasa allí.
	pon := func() {
		s.apuntar(Apunte{Proyecto: "web", Marca: &plan.Marca{Proyecto: "web", Falta: "cargo-nextest"}}, ahora)
	}
	if pon(); len(s.marcas(ahora)) != 1 || len(s.marcas(ahora.Add(25*time.Hour))) != 0 {
		t.Errorf("%+v", s.Marcas)
	}
	s.apuntar(Apunte{Proyecto: "web", Huella: "h9", Bueno: true, Usa: []string{"cargo"}}, ahora)
	if len(s.Marcas) != 1 {
		t.Error("ese comando no lo usaba")
	}
	s.apuntar(Apunte{Proyecto: "web", Huella: "h9", Bueno: true, Usa: []string{"cargo", "cargo-nextest"}}, ahora)
	if len(s.Marcas) != 0 {
		t.Error("si allí ya va, la marca sobra")
	}
	// La de unos tests se va si ese mismo comando pasa, aunque sea con otro lockfile.
	s.apuntar(Apunte{Proyecto: "web", Runner: "pytest", Marca: &plan.Marca{Proyecto: "web", Runner: "pytest", Huella: "h1"}}, ahora)
	if s.apuntar(Apunte{Proyecto: "web", Runner: "pytest", Huella: "h2", Bueno: true}, ahora); len(s.Marcas) != 1 {
		t.Error("que pase otro comando no la quita")
	}
	if s.apuntar(Apunte{Proyecto: "web", Runner: "pytest", Huella: "h1", Bueno: true}, ahora); len(s.Marcas) != 0 {
		t.Error("ese comando ya pasa")
	}
	// Repetir la misma marca no la duplica.
	for range 3 {
		s.apuntar(Apunte{Proyecto: "web", Runner: "pytest", Marca: &plan.Marca{Proyecto: "web", Runner: "pytest"}}, ahora)
	}
	if len(s.Marcas) != 1 {
		t.Errorf("%d marcas iguales", len(s.Marcas))
	}
	// No crece sin fin.
	for i := range maxPasados + 50 {
		s.apuntar(Apunte{Proyecto: "p", Runner: "x", Huella: time.Duration(i).String(), Bueno: true}, ahora.Add(time.Duration(i)))
	}
	if err := s.guardar(ahora); err != nil || len(s.Pasados) != maxPasados {
		t.Errorf("%d recordados, %v", len(s.Pasados), err)
	}
	if !s.estreno(&Pedido{Proyecto: "p", Runner: "x", Huella: time.Duration(maxPasados + 49).String()}).Pasado {
		t.Error("tiene que olvidar los viejos, no los nuevos")
	}
}

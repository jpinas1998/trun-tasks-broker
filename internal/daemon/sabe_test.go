package daemon

import (
	"testing"
	"time"

	"trun/internal/plan"
)

func TestSabe(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	now := time.Now()
	s := leerSabe()
	p := &Pedido{Project: "web", Fingerprint: "h1", Runner: "pytest"}
	if s.estreno(p).Pasado {
		t.Error("recién estrenado no ha pasado nada")
	}
	s.apuntar(Apunte{Project: "web", Fingerprint: "h1", Runner: "pytest", Bueno: true, Omitidos: 3}, now)
	if e := s.estreno(p); !e.Pasado || e.Omitidos != 3 {
		t.Errorf("%+v", e)
	}
	otro := &Pedido{Project: "web", Fingerprint: "h2", Runner: "pytest"}
	if s.estreno(otro).Pasado {
		t.Error("otro comando del mismo runner no está estrenado")
	}
	// Que pasen otros no dice nada de este, ni la batería entera.
	s.apuntar(Apunte{Project: "web", Fingerprint: "h3", Runner: "pytest", Bueno: true}, now)
	if s.estreno(otro).Pasado || s.estreno(&Pedido{Project: "api", Fingerprint: "h1", Runner: "pytest"}).Pasado {
		t.Error("solo cuenta ese comando en ese proyecto")
	}
	// La de un solo comando no toca lo que se sabe de los demás, y caben varias.
	for _, h := range []string{"x1", "x2", "x1"} {
		s.apuntar(Apunte{Project: "web", Fingerprint: h, Runner: "pytest", Mark: &plan.Mark{Project: "web", Fingerprint: h, Only: true, Runner: "pytest"}}, now)
	}
	if !s.estreno(p).Pasado || len(s.Marks) != 2 {
		t.Errorf("%+v", s.Marks)
	}
	// Una marca borra lo que se sabía de ese runner, caduca en un día y se guarda en disco.
	s.apuntar(Apunte{Project: "web", Runner: "pytest", Mark: &plan.Mark{Project: "web", Runner: "pytest", Reason: "falla"}}, now)
	s.apuntar(Apunte{Project: "web", Mark: &plan.Mark{Project: "web", Missing: "flutter", Reason: "no tiene flutter"}}, now)
	if s.estreno(p).Pasado {
		t.Error("tras una marca, la próxima cuenta como la primera")
	}
	if err := s.guardar(now); err != nil {
		t.Fatal(err)
	}
	if s = leerSabe(); len(s.Marks) != 2 {
		t.Fatalf("%+v", s.Marks)
	}
	if err := s.guardar(now.Add(25 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(s.Marks) != 1 || s.Marks[0].Missing != "flutter" {
		t.Errorf("pasado un día solo queda lo que falta: %+v", s.Marks)
	}
	s.apuntar(Apunte{Project: "web", Mark: &plan.Mark{Project: "web", Reason: "no se instalan las dependencias"}}, now)
	s.apuntar(Apunte{Project: "web", Instalo: true}, now)
	if len(s.Marks) != 1 || s.Marks[0].Missing != "flutter" {
		t.Errorf("si se instalan, deja de estar marcado por eso: %+v", s.Marks)
	}
	s.probar("web")
	if len(s.Marks) != 0 {
		t.Error("«Volver a probar» quita las marcas del proyecto")
	}
	// Lo que los equipos no anuncian nadie sabe cuándo aparece: la marca dura un día, o hasta
	// que un comando que lo usa pasa allí.
	pon := func() {
		s.apuntar(Apunte{Project: "web", Mark: &plan.Mark{Project: "web", Missing: "cargo-nextest"}}, now)
	}
	if pon(); len(s.marcas(now)) != 1 || len(s.marcas(now.Add(25*time.Hour))) != 0 {
		t.Errorf("%+v", s.Marks)
	}
	s.apuntar(Apunte{Project: "web", Fingerprint: "h9", Bueno: true, Usa: []string{"cargo"}}, now)
	if len(s.Marks) != 1 {
		t.Error("ese comando no lo usaba")
	}
	s.apuntar(Apunte{Project: "web", Fingerprint: "h9", Bueno: true, Usa: []string{"cargo", "cargo-nextest"}}, now)
	if len(s.Marks) != 0 {
		t.Error("si allí ya va, la marca sobra")
	}
	// La de unos tests se va si ese mismo comando pasa, aunque sea con otro lockfile.
	s.apuntar(Apunte{Project: "web", Runner: "pytest", Mark: &plan.Mark{Project: "web", Runner: "pytest", Fingerprint: "h1"}}, now)
	if s.apuntar(Apunte{Project: "web", Runner: "pytest", Fingerprint: "h2", Bueno: true}, now); len(s.Marks) != 1 {
		t.Error("que pase otro comando no la quita")
	}
	if s.apuntar(Apunte{Project: "web", Runner: "pytest", Fingerprint: "h1", Bueno: true}, now); len(s.Marks) != 0 {
		t.Error("ese comando ya pasa")
	}
	// Repetir la misma marca no la duplica.
	for range 3 {
		s.apuntar(Apunte{Project: "web", Runner: "pytest", Mark: &plan.Mark{Project: "web", Runner: "pytest"}}, now)
	}
	if len(s.Marks) != 1 {
		t.Errorf("%d marcas iguales", len(s.Marks))
	}
	// No crece sin fin.
	for i := range maxPasados + 50 {
		s.apuntar(Apunte{Project: "p", Runner: "x", Fingerprint: time.Duration(i).String(), Bueno: true}, now.Add(time.Duration(i)))
	}
	if err := s.guardar(now); err != nil || len(s.Pasados) != maxPasados {
		t.Errorf("%d recordados, %v", len(s.Pasados), err)
	}
	if !s.estreno(&Pedido{Project: "p", Runner: "x", Fingerprint: time.Duration(maxPasados + 49).String()}).Pasado {
		t.Error("tiene que olvidar los viejos, no los nuevos")
	}
}

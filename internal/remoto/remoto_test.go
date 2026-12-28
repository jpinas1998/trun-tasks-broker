package remoto

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"trun/internal/copia"
	"trun/internal/perfil"
	"trun/internal/proceso"
	"trun/internal/sistema"
)

type banco struct {
	*testing.T
	o        Orden
	or       copia.Origin
	sal      bytes.Buffer
	mal      bytes.Buffer
	fases    []Fase
	secretos []string
	ent      []string // entorno del equipo que ejecuta
	limite   sistema.Limite
	cortar   func() // cierra la conexión
	tubo     *Tubo
	listo    chan struct{}
}

func escribe(t *testing.T, raiz string, fs map[string]string) {
	t.Helper()
	for n, c := range fs {
		f := filepath.Join(raiz, n)
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func newOne(t *testing.T, fs map[string]string) *banco {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("TRUN_HOME", filepath.Join(d, "allí"))
	raiz := filepath.Join(d, "mi proyecto")
	escribe(t, raiz, fs)
	if b, err := exec.Command("git", "init", "-q", raiz).CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
	viejo := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(viejo) })
	return &banco{T: t, or: copia.Origin{Raiz: raiz, Comun: filepath.Join(raiz, ".git"), Almacen: filepath.Join(d, "objetos.git")},
		o: Orden{ID: 7, Raiz: raiz, Copia: "web@principal-1a", Umask: 0o022, Nucleos: 2}, ent: []string{"PATH=" + os.Getenv("PATH"), "DE_ALLI=1"}, listo: make(chan struct{})}
}

func (b *banco) corre(argv ...string) (End, Recogido, error) {
	b.Helper()
	b.o.Argv = argv
	b.sal.Reset()
	b.mal.Reset()
	b.fases = nil
	r1, w1 := io.Pipe() // de quien lanza al ejecutor
	r2, w2 := io.Pipe()
	hecho := make(chan struct{})
	go func() {
		_ = Ejecutar(r1, w2)
		w2.Close()
		r1.Close()
		close(hecho)
	}()
	b.cortar = func() { w1.Close(); r2.Close() }
	b.tubo = NuevoTubo(r2, w1)
	if err := b.tubo.EnviarJSON(TAnfitrion, Anfitrion{Equipo: "mac-1a", Limite: b.limite, Hilos: true, Entorno: b.ent}); err != nil {
		b.Fatal(err)
	}
	l := &Lance{T: b.tubo, Orden: b.o, Origin: b.or, Equipo: "x", Salida: &b.sal, Error: &b.mal, AlFase: func(f Fase) {
		b.fases = append(b.fases, f)
		if f.Fase == FaseEjecutando {
			select {
			case b.listo <- struct{}{}:
			default:
			}
		}
	}, Secretos: func(ss []string) { b.secretos = ss }, Siguen: func([]string) ([]string, error) { return []string{"seguido.xml", "informes/seguido.md"}, nil }}
	end, rec, err := l.Correr(context.Background())
	b.cortar()
	select {
	case <-hecho:
	case <-time.After(20 * time.Second):
		b.Fatal("el ejecutor no termina")
	}
	return end, rec, err
}

// CA-5 y CA-6: las dos salidas byte a byte, el código y las rutas de aquí.
func TestCorrer(t *testing.T) {
	b := newOne(t, map[string]string{"sub/x.sh": "#!/bin/sh\nprintf 'uno\\033[1m\\r\\n'; printf 'mal\\n' >&2; pwd; echo \"$TRUN_CORES $OMP_NUM_THREADS $DE_ALLI $MIA $FORCE_COLOR\"; printf fin; exit 3\n"})
	b.o.Cwd, b.o.Vars, b.o.Entorno = "sub", []string{"MIA=" + b.o.Raiz + "/a"}, []string{"FORCE_COLOR=1"}
	end, _, err := b.corre("./x.sh")
	if err != nil {
		t.Fatal(err)
	}
	if q := "uno\x1b[1m\r\n" + b.o.Raiz + "/sub\n2 1 1 " + b.o.Raiz + "/a 1\nfin"; b.sal.String() != q || b.mal.String() != "mal\n" || end.Codigo != 3 || end.Etapa != "" {
		t.Errorf("salida %q\nerror %q\n%+v", b.sal.String(), b.mal.String(), end)
	}
	if end.DepsMS != 0 || len(end.Cambiados)+len(end.Nuevos)+len(end.Ignorados) != 0 {
		t.Errorf("%+v", end)
	}
}

// RF-37: allí git da la lista de ficheros, y no hay historial.
func TestGitDeLaCopia(t *testing.T) {
	b := newOne(t, map[string]string{"a.js": "a", "sub/b.js": "b", ".gitignore": "dist\n", "dist/x": "x"})
	end, _, err := b.corre("/bin/sh", "-c", "cd sub; git ls-files --full-name :/; git rev-parse -q --verify HEAD || echo sin commits; git rev-parse --show-toplevel")
	if q := ".gitignore\na.js\nsub/b.js\nsin commits\n" + b.o.Raiz + "\n"; err != nil || b.sal.String() != q || len(end.Nuevos)+len(end.Cambiados)+len(end.Ignorados) > 0 {
		t.Errorf("%q %+v %v", b.sal.String(), end, err)
	}
}

// Con un terminal, el comando ve un terminal del mismo tamaño y recibe lo que se teclea.
func TestTerminal(t *testing.T) {
	b := newOne(t, map[string]string{"x.sh": "#!/bin/sh\n[ -t 0 ] && [ -t 1 ] && [ -t 2 ] && stty size; read x; echo \"leído $x\"\n"})
	b.o.Terminal = proceso.Terminal{Entrada: true, Salida: true, Error: true, Juntas: true, Filas: 31, Columnas: 97}
	go func() { <-b.listo; time.Sleep(200 * time.Millisecond); _ = b.tubo.Enviar(TTeclas, []byte("hola\r")) }()
	end, _, err := b.corre("./x.sh")
	if err != nil || end.Codigo != 0 || !strings.Contains(b.sal.String(), "31 97\r\n") || !strings.Contains(b.sal.String(), "leído hola\r\n") {
		t.Errorf("%q %+v %v", b.sal.String(), end, err)
	}
}

// CA-7: se instala cuando cambia el lockfile, y solo entonces; con sus programas delante.
func TestDependencias(t *testing.T) {
	b := newOne(t, map[string]string{"cerrojo.lock": "1", ".gitignore": "node_modules\ngenerado\n",
		"instala.sh": "#!/bin/sh\necho instalando\nmkdir -p node_modules/.bin generado; echo g > generado/g; printf '#!/bin/sh\\necho soy $(cat cerrojo.lock)\\n' > node_modules/.bin/mio; chmod +x node_modules/.bin/mio; [ \"$(cat cerrojo.lock)\" != malo ]\n"})
	b.o.Deps = []perfil.Dependencia{{Dir: ".", Lockfiles: []string{"cerrojo.lock"}, Instalar: []string{"./instala.sh"}}}
	end, _, err := b.corre("mio")
	if err != nil || b.sal.String() != "soy 1\n" || end.DepsMS == 0 || len(b.fases) != 2 || b.fases[0].Fase != FaseInstalando {
		t.Fatalf("%q %+v %+v %v", b.sal.String(), end, b.fases, err)
	}
	if end, _, _ = b.corre("/bin/cat", "generado/g"); end.DepsMS != 0 || len(b.fases) != 1 || b.sal.String() != "g\n" {
		t.Errorf("sin cambios: %q %+v %+v", b.sal.String(), end, b.fases)
	}
	escribe(t, b.o.Raiz, map[string]string{"cerrojo.lock": "malo"})
	if end, _, _ = b.corre("mio"); end.Etapa != EtapaDeps || end.Codigo != 1 || string(end.Salida) != "instalando\n" || b.sal.Len() > 0 {
		t.Errorf("instalación que falla: %+v %q", end, end.Salida)
	}
	escribe(t, b.o.Raiz, map[string]string{"cerrojo.lock": "2"})
	if end, _, _ = b.corre("mio"); end.DepsMS == 0 || b.sal.String() != "soy 2\n" {
		t.Errorf("tras arreglarlo: %+v %q", end, b.sal.String())
	}
}

// Dos lockfiles en la misma carpeta no se reinstalan uno al otro sin fin.
func TestDosInstalaciones(t *testing.T) {
	b := newOne(t, map[string]string{"uv.lock": "1", "pnpm-lock.yaml": "1", "i.sh": "#!/bin/sh\nexit 0\n"})
	py := []perfil.Dependencia{{Dir: ".", Lockfiles: []string{"uv.lock"}, Instalar: []string{"./i.sh", "py"}}}
	js := []perfil.Dependencia{{Dir: ".", Lockfiles: []string{"pnpm-lock.yaml"}, Instalar: []string{"./i.sh", "js"}}}
	for i, ds := range [][]perfil.Dependencia{py, js, py, js} {
		b.o.Deps = ds
		if end, _, err := b.corre("/bin/echo"); err != nil || (end.DepsMS > 0 || len(b.fases) > 1) != (i < 2) {
			t.Errorf("%d: %+v %+v %v", i, end, b.fases, err)
		}
	}
}

// RNF-14: quien lanza sabe qué secretos del otro equipo no puede guardar, antes de verlos.
func TestSecretosDeAlli(t *testing.T) {
	b := newOne(t, map[string]string{"a": "a"})
	b.ent = append(b.ent, "API_TOKEN=muy-secreto-1", "NOMBRE=corriente-largo")
	if _, _, err := b.corre("/bin/sh", "-c", "echo $API_TOKEN"); err != nil || b.sal.String() != "muy-secreto-1\n" {
		t.Errorf("la salida no se toca: %q %v", b.sal.String(), err)
	}
	if !slices.Equal(b.secretos, []string{"muy-secreto-1"}) {
		t.Errorf("%q", b.secretos)
	}
}

// CA-10: lo que falta se dice por su nombre, se sepa antes o al ejecutar.
func TestFalta(t *testing.T) {
	b := newOne(t, map[string]string{"x.sh": "#!/bin/sh\nno-existe-tampoco --version\n"})
	b.o.Repite = true
	if end, _, err := b.corre("no-existe", "test"); err != nil || end.Etapa != EtapaFalta || end.Missing != "no-existe" || end.Codigo != 127 {
		t.Errorf("%+v %v", end, err)
	}
	if end, _, err := b.corre("./x.sh"); err != nil || end.Etapa != EtapaFalta || end.Missing != "no-existe-tampoco" {
		t.Errorf("%+v %v %q", end, err, b.mal.String())
	}
	b.o.Deps = []perfil.Dependencia{{Dir: ".", Lockfiles: []string{"x.sh"}, Instalar: []string{"uvx-no-existe", "sync"}}}
	if end, _, err := b.corre("/bin/echo"); err != nil || end.Etapa != EtapaFalta || end.Missing != "uvx-no-existe" {
		t.Errorf("%+v %v", end, err)
	}
}

// CA-26, CA-13 y CA-36: qué vuelve, qué se respeta y qué se cuenta.
func TestVuelve(t *testing.T) {
	b := newOne(t, map[string]string{".gitignore": "dist\n.next\nr.xml\nextra\n", "a.txt": "a", "seguido.xml": "mío", "dist/viejo.js": "v", ".next/viejo": "v", ".next/cache/mia": "c",
		"x.sh": "#!/bin/sh\nmkdir -p dist/sub .next/cache extra; echo n > dist/sub/n.js; ln -s sub/n.js dist/l; echo b > .next/BUILD_ID; echo c > .next/cache/suya\n" +
			"echo \"<f p='$PWD/a.py'/>\" > r.xml; echo otro > seguido.xml; echo s > nuevo.snap; echo b > a.txt; echo e > extra/e; chmod 750 dist/sub/n.js; exit 1\n"})
	b.o.Vuelve, b.o.Informes = []string{"dist", ".next", "no-sale"}, []string{"r.xml", "seguido.xml"}
	b.o.Enteras = true
	end, rec, err := b.corre("./x.sh")
	if err != nil || end.Codigo != 1 {
		t.Fatal(err, end)
	}
	lee := func(n string) string { x, _ := os.ReadFile(filepath.Join(b.o.Raiz, n)); return string(x) }
	if lee("dist/viejo.js") != "v" || lee("r.xml") != "" {
		t.Error("hasta que se sepa si vale, aquí no cambia nada")
	}
	if err := rec.Poner(); err != nil {
		t.Fatal(err)
	}
	for n, q := range map[string]string{"dist/sub/n.js": "n\n", "dist/l": "n\n", "dist/viejo.js": "", ".next/BUILD_ID": "b\n", ".next/viejo": "", ".next/cache/mia": "c", ".next/cache/suya": "",
		"r.xml": "<f p='" + b.o.Raiz + "/a.py'/>\n", "seguido.xml": "mío", "a.txt": "a", "nuevo.snap": ""} {
		if lee(n) != q {
			t.Errorf("%s: %q, se esperaba %q", n, lee(n), q)
		}
	}
	if st, _ := os.Stat(filepath.Join(b.o.Raiz, "dist/sub/n.js")); st == nil || st.Mode().Perm() != 0o750 {
		t.Error("permisos de lo que vuelve")
	}
	if !slices.Equal(rec.Dejadas, []string{"seguido.xml"}) || !slices.Equal(rec.Raices, []string{".next", "dist", "r.xml"}) || !slices.Equal(end.StillMissing, []string{"no-sale"}) {
		t.Errorf("%+v %+v", rec, end)
	}
	if !slices.Equal(end.Cambiados, []string{"a.txt", "seguido.xml"}) || !slices.Equal(end.Nuevos, []string{"nuevo.snap"}) || !slices.Equal(end.Ignorados, []string{".next/", "dist/", "extra/", "r.xml"}) {
		t.Errorf("%+v", end)
	}
	if m, _ := filepath.Glob(filepath.Join(b.o.Raiz, ".trun-*")); len(m) > 0 {
		t.Errorf("queda %q", m)
	}
	// La siguiente vez empieza limpio: allí no queda nada de lo anterior.
	if _, _, err = b.corre("/bin/sh", "-c", "ls; ls dist extra; cat a.txt"); err != nil || strings.Contains(b.sal.String(), "nuevo.snap") || strings.Contains(b.sal.String(), "n.js") {
		t.Errorf("%q %v", b.sal.String(), err)
	}
}

// R-18 y CA-37: de una carpeta que declara la persona solo vuelve lo que el trabajo creó o
// cambió. Lo suyo no se borra, ni se pisa si lo toca mientras tanto.
func TestVuelveSinPisar(t *testing.T) {
	b := newOne(t, map[string]string{".gitignore": "informes/hist\n", "informes/notas.md": "mías", "informes/datos.csv": "1", "informes/seguido.md": "s", "informes/hist/ayer.html": "ayer", "otro.csv": "o",
		"x.sh": "#!/bin/sh\nmkdir -p informes/hist; echo \"$PWD\" > informes/r.xml; echo 2 >> informes/datos.csv; echo x > informes/seguido.md; echo hoy > informes/hist/hoy.html; echo suya > informes/luego.md; touch informes/ya\n" +
			"while [ ! -e \"$1\" ]; do sleep 0.05; done; exit 1\n"})
	b.o.Vuelve, b.o.Informes = []string{"informes", "*.csv"}, []string{"informes/r.xml"} // el informe está dentro: viaja una vez
	lee := func(n string) string { x, _ := os.ReadFile(filepath.Join(b.o.Raiz, n)); return string(x) }
	sigue := filepath.Join(t.TempDir(), "sigue")
	go func() {
		time.Sleep(300 * time.Millisecond) // la copia ya ha salido
		escribe(t, b.o.Raiz, map[string]string{"informes/notas.md": "cambiadas", "informes/luego.md": "mía", "informes/nuevo.md": "n"})
		_ = os.WriteFile(sigue, nil, 0o600)
	}()
	end, rec, err := b.corre("./x.sh", sigue)
	if err != nil || end.Codigo != 1 {
		t.Fatal(err, end)
	}
	if err := rec.Poner(); err != nil {
		t.Fatal(err)
	}
	for n, q := range map[string]string{"informes/notas.md": "cambiadas", "informes/nuevo.md": "n", "informes/luego.md": "mía", "informes/datos.csv": "12\n", "informes/seguido.md": "s",
		"informes/hist/ayer.html": "ayer", "informes/hist/hoy.html": "hoy\n", "informes/r.xml": b.o.Raiz + "\n", "otro.csv": "o"} {
		if lee(n) != q {
			t.Errorf("%s: %q, se esperaba %q", n, lee(n), q)
		}
	}
	if !slices.Equal(rec.Tocadas, []string{"informes/luego.md"}) || !slices.Equal(rec.Dejadas, []string{"informes/seguido.md"}) {
		t.Errorf("%+v", rec)
	}
	// Lo que se tira no deja rastro.
	if _, rec, err = b.corre("./x.sh", sigue); err != nil {
		t.Fatal(err)
	}
	if rec.Tirar(); lee("informes/datos.csv") != "12\n" {
		t.Error("tirar no cambia nada")
	}
	if m, _ := filepath.Glob(filepath.Join(b.o.Raiz, ".trun-*")); len(m) > 0 {
		t.Errorf("queda %q", m)
	}
}

// R-25: un script que acaba en 127 pudo hacer cosas antes: vale su código.
func TestFalta127(t *testing.T) {
	b := newOne(t, map[string]string{"x.sh": "#!/bin/sh\necho envía\nno-existe-este\n"})
	if end, _, err := b.corre("./x.sh"); err != nil || end.Codigo != 127 || end.Etapa != "" {
		t.Errorf("%+v %v", end, err)
	}
	b.o.Repite = true
	if end, _, err := b.corre("./x.sh"); err != nil || end.Etapa != EtapaFalta || end.Missing != "no-existe-este" {
		t.Errorf("%+v %v", end, err)
	}
}

// CA-29: si lo que hay allí está roto, la copia va entera y el trabajo sale igual.
func TestCopiaRota(t *testing.T) {
	b := newOne(t, map[string]string{"a.txt": strings.Repeat("uno\n", 500), "b.txt": "b"})
	if _, _, err := b.corre("/bin/cat", "b.txt"); err != nil {
		t.Fatal(err)
	}
	packs, _ := filepath.Glob(filepath.Join(os.Getenv("TRUN_HOME"), "mirrors/*/*/objects/pack/*"))
	if len(packs) == 0 {
		t.Fatal("no hay nada que romper")
	}
	for _, p := range packs {
		os.Remove(p)
	}
	escribe(t, b.o.Raiz, map[string]string{"a.txt": strings.Repeat("uno\n", 500) + "dos"})
	end, _, err := b.corre("/usr/bin/tail", "-c", "3", "a.txt")
	if err != nil || end.Etapa != "" || b.sal.String() != "dos" {
		t.Errorf("%+v %v %q", end, err, b.sal.String())
	}
	os.Chmod(filepath.Join(os.Getenv("TRUN_HOME"), "mirrors", "mac-1a"), 0o500) // y si no hay manera, se dice
	defer os.Chmod(filepath.Join(os.Getenv("TRUN_HOME"), "mirrors", "mac-1a"), 0o700)
	os.RemoveAll(filepath.Join(os.Getenv("TRUN_HOME"), "work"))
	b.o.Copia = "otra@principal-2b"
	if end, _, err = b.corre("/bin/echo"); err != nil || end.Etapa != EtapaCopia {
		t.Errorf("%+v %v", end, err)
	}
}

func vivos(mark string) string {
	b, _ := exec.Command("pgrep", "-fl", mark).Output()
	return strings.TrimSpace(string(b))
}

// CA-11 y CA-14: al cortar o al terminar, allí no queda ningún proceso.
func TestSinRestos(t *testing.T) {
	mark := strconv.Itoa(870000000 + os.Getpid()) // cabe en `sleep`, y distinta en cada copia de la prueba
	b := newOne(t, map[string]string{"x.sh": "#!/bin/bash\ntrap '' TERM\n(trap '' TERM; exec sleep " + mark + ") &\nsleep " + mark + "\n"})
	go func() { <-b.listo; time.Sleep(300 * time.Millisecond); b.cortar() }()
	t0 := time.Now()
	if _, _, err := b.corre("./x.sh"); err == nil {
		t.Error("un corte no se nota")
	}
	if d := time.Since(t0); d > 8*time.Second || vivos("sleep "+mark) != "" {
		t.Errorf("tras el corte, a los %s quedan: %s", d, vivos("sleep "+mark))
	}
	puesto := filepath.Join(t.TempDir(), "puesto") // sin el trap puesto, el Ctrl-C lo mata sin decir nada
	go func() {
		<-b.listo
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(puesto); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		_ = b.tubo.Enviar(TSenal, []byte{byte(syscall.SIGINT)})
	}()
	escribe(t, b.o.Raiz, map[string]string{"x.sh": "#!/bin/bash\ntrap 'echo adiós; exit 130' INT\nsleep " + mark + " &\n: > '" + puesto + "'\nwait\n"})
	end, _, err := b.corre("./x.sh")
	if err != nil || end.Codigo != 130 || b.sal.String() != "adiós\n" || vivos("sleep "+mark) != "" {
		t.Errorf("Ctrl-C: %+v %v %q, quedan %s", end, err, b.sal.String(), vivos("sleep "+mark))
	}
	go func() { <-b.listo; time.Sleep(300 * time.Millisecond); _ = b.tubo.Enviar(TTerminar, nil) }()
	escribe(t, b.o.Raiz, map[string]string{"x.sh": "#!/bin/bash\nsleep " + mark + " & sleep " + mark + "\n"})
	if end, _, err = b.corre("./x.sh"); err != nil || end.Codigo != 143 || vivos("sleep "+mark) != "" {
		t.Errorf("terminar: %+v %v, quedan %s", end, err, vivos("sleep "+mark))
	}
}

// CA-31: los permisos por defecto son los de quien lanza.
func TestUmask(t *testing.T) {
	b := newOne(t, map[string]string{"a": "a"})
	b.o.Umask = 0o027
	if _, _, err := b.corre("/bin/sh", "-c", "umask; touch n; ls -l n | cut -c1-10"); err != nil || b.sal.String() != "0027\n-rw-r-----\n" {
		t.Errorf("%q %v", b.sal.String(), err)
	}
}

// R-14: cada instalación cuenta por sí sola, y si un trabajo borra lo instalado se repite.
func TestInstalacionesQueSePierden(t *testing.T) {
	b := newOne(t, map[string]string{"uno.lock": "1", "dos.lock": "malo", ".gitignore": "generado\nnode_modules\n",
		"uno.sh": "#!/bin/sh\nmkdir -p generado node_modules/.bin; echo g > generado/cliente.py\nprintf '#!/bin/sh\\necho 1 passed\\n' > node_modules/.bin/mitest; chmod +x node_modules/.bin/mitest\n",
		"dos.sh": "#!/bin/sh\n[ \"$(cat dos.lock)\" != malo ]\n"})
	b.o.Repite = true
	b.o.Deps = []perfil.Dependencia{{Dir: ".", Lockfiles: []string{"uno.lock"}, Instalar: []string{"./uno.sh"}}, {Dir: ".", Lockfiles: []string{"dos.lock"}, Instalar: []string{"./dos.sh"}}}
	if end, _, err := b.corre("/bin/cat", "generado/cliente.py"); err != nil || end.Etapa != EtapaDeps {
		t.Fatalf("la segunda tenía que fallar: %+v %v", end, err)
	}
	escribe(t, b.o.Raiz, map[string]string{"dos.lock": "2"})
	for range 2 {
		if end, _, err := b.corre("/bin/cat", "generado/cliente.py"); err != nil || end.Codigo != 0 || end.Etapa != "" {
			t.Fatalf("se perdió lo que generó la primera: %+v %v %q", end, err, b.mal.String())
		}
	}
	if end, _, _ := b.corre("mitest"); end.Codigo != 0 || end.DepsMS != 0 {
		t.Fatalf("no hacía falta instalar: %+v", end)
	}
	b.corre("rm", "-rf", "node_modules")
	if end, _, _ := b.corre("mitest"); end.Codigo != 0 || end.Etapa != "" {
		t.Errorf("sin node_modules: %+v", end)
	}
}

// R-18: de una salida declarada no vuelven las dependencias instaladas allí; las que haya
// puesto el propio build, sí.
func TestDependenciasEnUnaSalida(t *testing.T) {
	b := newOne(t, map[string]string{".gitignore": "node_modules\nlib\n", "p.lock": "1", "functions/index.ts": "x", "functions/node_modules/nativo/a.node": "de aquí",
		"i.sh": "#!/bin/sh\nmkdir -p functions/node_modules/nativo; printf '\\177ELFalli' > functions/node_modules/nativo/a.node\n",
		"x.sh": "#!/bin/sh\nmkdir -p functions/lib/node_modules/y; echo js > functions/lib/i.js; echo y > functions/lib/node_modules/y/y.js\n"})
	b.o.Vuelve = []string{"functions"}
	b.o.Deps = []perfil.Dependencia{{Dir: ".", Lockfiles: []string{"p.lock"}, Instalar: []string{"./i.sh"}}}
	end, rec, err := b.corre("./x.sh")
	if err != nil || end.Codigo != 0 || rec.Poner() != nil {
		t.Fatalf("%+v %v %+v", end, err, rec)
	}
	for n, q := range map[string]string{"node_modules/nativo/a.node": "de aquí", "lib/i.js": "js\n", "lib/node_modules/y/y.js": "y\n"} {
		if x, _ := os.ReadFile(filepath.Join(b.o.Raiz, "functions", n)); string(x) != q {
			t.Errorf("%s: %q", n, x)
		}
	}
}

// `next build` no toca lo del servidor de desarrollo, y un repositorio nunca se sustituye.
func TestLoQueNoSeSustituye(t *testing.T) {
	b := newOne(t, map[string]string{".gitignore": ".next\ndist\n", ".next/dev/lock": "en marcha", ".next/viejo": "v", ".next/lock": "mío", "dist/viejo": "v",
		"x.sh": "#!/bin/sh\nmkdir -p .next/dev dist; echo b > .next/BUILD_ID; echo l > .next/lock; echo d > .next/dev/lock; echo n > dist/nuevo\n"})
	b.o.Vuelve, b.o.Enteras = []string{".next"}, true
	_, rec, err := b.corre("./x.sh")
	if err != nil || rec.Poner() != nil {
		t.Fatalf("%v %+v", err, rec)
	}
	for n, q := range map[string]string{"dev/lock": "en marcha", "lock": "mío", "BUILD_ID": "b\n", "viejo": ""} {
		if x, _ := os.ReadFile(filepath.Join(b.o.Raiz, ".next", n)); string(x) != q {
			t.Errorf(".next/%s: %q", n, x)
		}
	}
	b.o.Vuelve = []string{"dist"}
	_, rec, _ = b.corre("./x.sh")
	escribe(t, b.o.Raiz, map[string]string{"dist/.git/HEAD": "ref: x"})
	if rec.Poner() == nil {
		t.Error("ha sustituido un repositorio")
	}
	if x, _ := os.ReadFile(filepath.Join(b.o.Raiz, "dist/.git/HEAD")); string(x) != "ref: x" {
		t.Errorf("el repositorio: %q", x)
	}
}

// Miles de salidas por un patrón: vuelven, y no parece que se haya cortado la conexión.
func TestMuchasSalidas(t *testing.T) {
	b := newOne(t, map[string]string{"x.sh": "#!/bin/sh\nmkdir -p datos; cd datos; i=0; while [ $i -lt 6000 ]; do : > " + strings.Repeat("n", 200) + "$i.json; i=$((i+1)); done\n"})
	b.o.Vuelve = []string{"datos/*.json"}
	end, rec, err := b.corre("./x.sh")
	if err != nil || end.Codigo != 0 || rec.Error != nil || len(rec.Raices) != 6000 {
		t.Fatalf("%+v %v %v %d", end, err, rec.Error, len(rec.Raices))
	}
}

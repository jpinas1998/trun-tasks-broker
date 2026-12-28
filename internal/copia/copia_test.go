package copia

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

type prueba struct {
	*testing.T
	o Origin
	d Destino
}

func git1(t *testing.T, dir string, a ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=x", "-c", "user.email=x@x", "-c", "commit.gpgsign=false"}, a...)...)
	c.Dir = dir
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", a, b)
	}
	return string(b)
}

func escribe(t *testing.T, raiz string, fs map[string]string) {
	t.Helper()
	for n, c := range fs {
		f := filepath.Join(raiz, n)
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func nueva(t *testing.T, conGit bool) *prueba {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	p := &prueba{T: t, o: Origin{Raiz: filepath.Join(d, "aquí", "mi web"), Almacen: filepath.Join(d, "objetos", "a.git")},
		d: Destino{Almacen: filepath.Join(d, "mirrors", "a.git"), Folder: filepath.Join(d, "allí", "web")}}
	_ = os.MkdirAll(p.o.Raiz, 0o755)
	if conGit {
		git1(t, p.o.Raiz, "init", "-q", "-b", "main")
		p.o.Comun = filepath.Join(p.o.Raiz, ".git")
	}
	return p
}

// lleva hace una copia completa y devuelve cuántos bytes han viajado.
func (p *prueba) lleva() int {
	p.Helper()
	f, err := p.o.Fotografiar(ctx)
	if err != nil {
		p.Fatal(err)
	}
	base := p.d.Ultima(ctx)
	if !p.o.Tiene(ctx, base) {
		base = ""
	}
	n := 0
	if base != f.Commit {
		var b bytes.Buffer
		if err := p.o.Empaquetar(ctx, f.Commit, base, &b); err != nil {
			p.Fatal(err)
		}
		n = b.Len()
		if err := p.d.Recibir(ctx, &b, f.Excluye); err != nil {
			p.Fatal(err)
		}
	}
	if err := p.d.Poner(ctx, f.Commit, f.Excluye); err != nil {
		p.Fatal(err)
	}
	if err := p.o.Entregada(ctx, "nuc", f.Commit); err != nil {
		p.Fatal(err)
	}
	return n
}

// arbol lee una carpeta entera, con nombres, contenido y permisos.
func arbol(t *testing.T, raiz string) map[string]string {
	t.Helper()
	r := map[string]string{}
	err := filepath.WalkDir(raiz, func(ruta string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		n, _ := filepath.Rel(raiz, ruta)
		if d.Type()&fs.ModeSymlink != 0 {
			l, _ := os.Readlink(ruta)
			r[n] = "→ " + l
			return nil
		}
		b, err := os.ReadFile(ruta)
		i, _ := d.Info()
		r[n] = string(b) + map[bool]string{true: " [x]"}[i.Mode()&0o111 != 0]
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (p *prueba) present(want ...string) {
	p.Helper()
	var ns []string
	for n := range arbol(p.T, p.d.Folder) {
		ns = append(ns, n)
	}
	slices.Sort(ns)
	slices.Sort(want)
	if !slices.Equal(ns, want) {
		p.Errorf("allí hay %q, se esperaba %q", ns, want)
	}
}

// CA-3: cambios sin commitear y ficheros nuevos, sin tocar nada del repositorio.
func TestTalComoEstaEnElDisco(t *testing.T) {
	p := nueva(t, true)
	r := p.o.Raiz
	escribe(t, r, map[string]string{"a.txt": "uno\n", "b.txt": "dos\n", "dir/c.txt": "tres\n", "sobra.txt": "x"})
	git1(t, r, "add", ".")
	git1(t, r, "commit", "-qm", "x")
	escribe(t, r, map[string]string{"a.txt": "stash\n"})
	git1(t, r, "stash")
	escribe(t, r, map[string]string{"a.txt": "cambiado\n", "nuevo ñ.txt": "nuevo\n", "b.txt": "en el índice\n", "guion.sh": "echo\n"})
	git1(t, r, "add", "b.txt")
	escribe(t, r, map[string]string{"b.txt": "y otra vez\n"})
	os.Remove(filepath.Join(r, "sobra.txt"))
	os.Chmod(filepath.Join(r, "guion.sh"), 0o755)
	os.Symlink("a.txt", filepath.Join(r, "enlace"))
	// Un gancho que avisaría si alguien lo ejecutara, y ajustes que alterarían la copia.
	escribe(t, r, map[string]string{".git/hooks/post-index-change": "#!/bin/sh\ntouch \"" + r + "/../gancho\"\n"})
	os.Chmod(filepath.Join(r, ".git/hooks/post-index-change"), 0o755)
	git1(t, r, "config", "core.autocrlf", "true")

	before := arbol(t, filepath.Join(r, ".git"))
	estado := git1(t, r, "--no-optional-locks", "status", "--porcelain") + git1(t, r, "stash", "list") + git1(t, r, "log", "--all", "--format=%H")
	p.lleva()
	if d := arbol(t, filepath.Join(r, ".git")); !igual(before, d) {
		t.Error("ha cambiado algo en .git")
	}
	if e := git1(t, r, "--no-optional-locks", "status", "--porcelain") + git1(t, r, "stash", "list") + git1(t, r, "log", "--all", "--format=%H"); e != estado {
		t.Errorf("antes:\n%s\ndespués:\n%s", estado, e)
	}
	if _, err := os.Stat(filepath.Join(r, "..", "gancho")); err == nil {
		t.Error("se ha ejecutado un gancho")
	}
	aqui := arbol(t, r)
	for n := range aqui {
		if strings.HasPrefix(n, ".git"+string(filepath.Separator)) {
			delete(aqui, n)
		}
	}
	if alli := arbol(t, p.d.Folder); !igual(aqui, alli) {
		t.Errorf("aquí %q\nallí %q", aqui, alli)
	}
}

func igual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// CA-23
func TestByteAByte(t *testing.T) {
	p := nueva(t, true)
	r := p.o.Raiz
	escribe(t, r, map[string]string{".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n*.txt text eol=lf\n*.id ident\n*.u16 working-tree-encoding=UTF-16\n",
		"grande.bin": "contenido de verdad", "crlf.txt": "a\r\nb\r\n", "v.id": "$Id$\n", "t.u16": "h\x00o\x00", "ajuste.json": "{}", "Foo.ts": "1",
		".gitignore": "*.log\n", "seguido.log": "lo sigue git"})
	git1(t, r, "-c", "filter.lfs.clean=cat", "add", "-f", ".gitattributes", "ajuste.json", "Foo.ts", ".gitignore", "seguido.log", "v.id")
	git1(t, r, "commit", "-qm", "x")
	git1(t, r, "update-index", "--skip-worktree", "ajuste.json")
	escribe(t, r, map[string]string{"ajuste.json": "{editado}", "otro.log": "no viaja"})
	p.lleva()
	alli := arbol(t, p.d.Folder)
	for n, c := range map[string]string{"grande.bin": "contenido de verdad", "crlf.txt": "a\r\nb\r\n", "v.id": "$Id$\n", "t.u16": "h\x00o\x00",
		"ajuste.json": "{editado}", "seguido.log": "lo sigue git", "Foo.ts": "1"} {
		if alli[n] != c {
			t.Errorf("%s: %q, no %q", n, alli[n], c)
		}
	}
	if _, ok := alli["otro.log"]; ok {
		t.Error("ha viajado un fichero ignorado")
	}
	// Renombrado solo en mayúsculas entre dos copias.
	if err := os.Rename(filepath.Join(r, "Foo.ts"), filepath.Join(r, "foo.ts")); err != nil {
		t.Fatal(err)
	}
	p.lleva()
	p.present(".gitattributes", ".gitignore", "ajuste.json", "crlf.txt", "foo.ts", "grande.bin", "seguido.log", "t.u16", "v.id")
}

// R-11: la segunda vez solo viaja lo que cambia, y nada si no cambia nada.
func TestSoloLoQueCambia(t *testing.T) {
	p := nueva(t, true)
	grande := make([]byte, 400_000)
	x := uint32(7)
	for i := range grande {
		x = x*1664525 + 1013904223
		grande[i] = byte(x >> 24)
	}
	escribe(t, p.o.Raiz, map[string]string{"g.dat": string(grande), "a.txt": "1"})
	if n := p.lleva(); n < 300_000 {
		t.Errorf("la primera copia lleva %d bytes", n)
	}
	if n := p.lleva(); n != 0 {
		t.Errorf("sin cambios han viajado %d bytes", n)
	}
	grande[200_000]++
	escribe(t, p.o.Raiz, map[string]string{"g.dat": string(grande), "a.txt": "2"})
	if n := p.lleva(); n == 0 || n > 20_000 {
		t.Errorf("con un byte cambiado han viajado %d", n)
	}
	// CA-29: si allí se pierde algo, la siguiente va entera y llega bien.
	if err := p.d.Olvidar(); err != nil {
		t.Fatal(err)
	}
	if n := p.lleva(); n < 300_000 {
		t.Errorf("la copia entera lleva %d bytes", n)
	}
	if arbol(t, p.d.Folder)["g.dat"] != string(grande) {
		t.Error("no ha llegado bien")
	}
}

// CA-29: un envío cortado a la mitad se nota, no deja la copia a medias.
func TestEnvioCortado(t *testing.T) {
	p := nueva(t, true)
	escribe(t, p.o.Raiz, map[string]string{"a.txt": "uno"})
	p.lleva()
	before := p.d.Ultima(ctx)
	escribe(t, p.o.Raiz, map[string]string{"a.txt": strings.Repeat("dos", 9000)})
	f, err := p.o.Fotografiar(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := p.o.Empaquetar(ctx, f.Commit, before, &b); err != nil {
		t.Fatal(err)
	}
	if err := p.d.Recibir(ctx, bytes.NewReader(b.Bytes()[:b.Len()/2]), ""); err == nil {
		t.Fatal("un envío a medias se ha dado por bueno")
	}
	if p.d.Ultima(ctx) != before || arbol(t, p.d.Folder)["a.txt"] != "uno" {
		t.Error("la copia que había ha cambiado")
	}
}

// CA-15: lo que git ignora no viaja, salvo lo declarado; y deja de viajar si se ignora después.
func TestSecretos(t *testing.T) {
	p := nueva(t, true)
	escribe(t, p.o.Raiz, map[string]string{".gitignore": ".env*\nlocal/\n", ".env": "CLAVE=1", ".env.test": "X=1", "local/a.json": "a", "local/b.txt": "b", "tarde.key": "s", "a": "a"})
	p.lleva()
	p.present(".gitignore", "a", "tarde.key")
	p.o.Incluir = []string{".env.test", "local/*.json", "no-existe"}
	p.lleva()
	p.present(".gitignore", "a", "tarde.key", ".env.test", "local/a.json")
	p.o.Incluir = []string{"local"}
	escribe(t, p.o.Raiz, map[string]string{".gitignore": ".env*\nlocal/\n*.key\n"})
	p.lleva()
	p.present(".gitignore", "a", "local/a.json", "local/b.txt")
	p.o.Incluir = nil
	p.lleva()
	p.present(".gitignore", "a")
	p.o.Incluir = []string{"../*"} // de fuera del proyecto, nada
	p.lleva()
	p.present(".gitignore", "a")
}

// CA-8 y R-12: se conservan dependencias y cachés, y se quita lo que dejó el anterior.
func TestDestinoLimpio(t *testing.T) {
	p := nueva(t, true)
	escribe(t, p.o.Raiz, map[string]string{".gitignore": "node_modules\ndist\n.next\nsrc/generado\n*.tsbuildinfo\n", "src/a.ts": "a", "package.json": "{}", "viejo/x.ts": "x"})
	p.lleva()
	escribe(t, p.d.Folder, map[string]string{"node_modules/x/i.js": "1", "src/generado/cliente.ts": "g"})
	if _, err := p.d.Instalado(ctx); err != nil {
		t.Fatal(err)
	}
	escribe(t, p.d.Folder, map[string]string{"src/a.ts": "tocado allí", "dist/index.js": "d", ".next/BUILD_ID": "1", ".next/cache/w": "c", "tsconfig.tsbuildinfo": "{}",
		"nuevo.snap": "s", "src/generado/cliente.ts": "g", "informes/uno/r.xml": "r", "solo/__pycache__/a.pyc": "p"})
	os.Chmod(filepath.Join(p.d.Folder, "informes", "uno"), 0o500)
	d, err := p.d.Mirar(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.Cambiados, []string{"src/a.ts"}) || !slices.Equal(d.Nuevos, []string{"informes/", "nuevo.snap"}) || !slices.Equal(d.Ignorados, []string{".next/", "dist/"}) {
		t.Errorf("%+v", d)
	}
	os.RemoveAll(filepath.Join(p.o.Raiz, "viejo"))
	p.lleva()
	p.present(".gitignore", "package.json", "src/a.ts", "node_modules/x/i.js", "src/generado/cliente.ts", ".next/cache/w", "tsconfig.tsbuildinfo", "solo/__pycache__/a.pyc")
	if arbol(t, p.d.Folder)["src/a.ts"] != "a" {
		t.Error("lo que el trabajo anterior cambió sigue cambiado")
	}
	if d, err = p.d.Mirar(ctx); err != nil || len(d.Cambiados)+len(d.Nuevos)+len(d.Ignorados) > 0 {
		t.Errorf("recién puesta: %+v %v", d, err)
	}
	// La copia entera tampoco pierde las dependencias.
	if err := p.d.Olvidar(); err != nil {
		t.Fatal(err)
	}
	p.lleva()
	if arbol(t, p.d.Folder)["src/generado/cliente.ts"] != "g" {
		t.Error("se ha perdido lo que generó la instalación")
	}
}

// RF-37: la copia es un git desechable: los mismos ficheros que aquí y ningún commit.
func TestRepositorioDeLaCopia(t *testing.T) {
	p := nueva(t, true)
	pon := func() {
		t.Helper()
		p.lleva()
		f, err := p.o.Fotografiar(ctx)
		if err == nil {
			err = p.d.Repositorio(f.Rama, f.Excluye)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	lista := func(dir string) string {
		ns := ceros([]byte(git1(t, dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard")))
		slices.Sort(ns)
		return strings.Join(ns, "|")
	}
	falla := func(a ...string) {
		t.Helper()
		c := exec.Command("git", a...)
		if c.Dir = p.d.Folder; c.Run() == nil {
			t.Errorf("git %v tendría que fallar", a)
		}
	}
	escribe(t, p.o.Raiz, map[string]string{".gitignore": "dist\n*.log\n", ".gitattributes": "* text=auto eol=crlf\n", "a.txt": "uno\r\ndos\r\n", "sigue.log": "s", "src/niño á.ts": "x"})
	git1(t, p.o.Raiz, "add", "-f", ".")
	git1(t, p.o.Raiz, "commit", "-qm", "uno")
	git1(t, p.o.Raiz, "checkout", "-qb", "tema/uno")
	escribe(t, p.o.Raiz, map[string]string{"a.txt": "tres\r\n", "nuevo.ts": "n", "dist/x.js": "d", "otro.log": "o", "mío": "m", ".git/info/exclude": "mío\n"})
	pon()
	if aqui, alli := lista(p.o.Raiz), lista(p.d.Folder); aqui != alli || !strings.Contains(aqui, "nuevo.ts") || !strings.Contains(aqui, "sigue.log") {
		t.Errorf("aquí %q y allí %q", aqui, alli)
	}
	git1(t, p.d.Folder, "diff", "--exit-code")
	if r := git1(t, p.d.Folder, "branch", "--show-current"); r != "tema/uno\n" {
		t.Errorf("rama %q", r)
	}
	falla("rev-parse", "--verify", "HEAD")
	falla("log")
	falla("describe", "--always")

	// Lo que le haga el trabajo no engaña a trun ni llega al siguiente.
	escribe(t, p.d.Folder, map[string]string{"a.txt": "tocado", "dist/y.js": "y"})
	git1(t, p.d.Folder, "add", "-A")
	git1(t, p.d.Folder, "commit", "-qm", "allí")
	git1(t, p.d.Folder, "config", "core.bare", "true")
	if d, err := p.d.Mirar(ctx); err != nil || !slices.Equal(d.Cambiados, []string{"a.txt"}) || len(d.Nuevos) > 0 || !slices.Equal(d.Ignorados, []string{"dist/"}) {
		t.Errorf("%+v %v", d, err)
	}
	pon()
	git1(t, p.d.Folder, "diff", "--exit-code")
	falla("log")
	if arbol(t, p.d.Folder)["a.txt"] != "tres\r\n" || lista(p.o.Raiz) != lista(p.d.Folder) {
		t.Error("queda algo del trabajo anterior")
	}

	// Fuera de una rama, y sin git.
	git1(t, p.o.Raiz, "stash", "-qu")
	git1(t, p.o.Raiz, "checkout", "-q", "--detach")
	pon()
	falla("rev-parse", "--verify", "HEAD")
	if err := p.d.Repositorio("", ""); err != nil || lacks(p.d.Folder, ".git") {
		t.Errorf("sin git allí tampoco lo hay: %v", err)
	}
	if f, err := nueva(t, false).o.Fotografiar(ctx); err != nil || f.Rama != "" {
		t.Errorf("%+v %v", f, err)
	}
}

// CA-39 y R-8: un worktree dentro no impide salir y no se copia; otro repositorio, sí.
func TestRepositoriosDentro(t *testing.T) {
	p := nueva(t, true)
	r := p.o.Raiz
	escribe(t, r, map[string]string{"a": "a"})
	git1(t, r, "add", ".")
	git1(t, r, "commit", "-qm", "x")
	git1(t, r, "worktree", "add", "-q", ".claude/worktrees/una rama", "-b", "rama")
	aj, pr, err := p.o.Dentro(ctx)
	if err != nil || len(aj) != 0 || !slices.Equal(pr, []string{".claude/worktrees/una rama"}) {
		t.Fatalf("%q %q %v", aj, pr, err)
	}
	p.lleva()
	p.present("a")
	// Desde el worktree: su propia copia, con el mismo .git común.
	w := nueva(t, false)
	w.o.Raiz, w.o.Comun = filepath.Join(r, ".claude/worktrees/una rama"), p.o.Comun
	escribe(t, w.o.Raiz, map[string]string{"b": "b"})
	w.lleva()
	w.present("a", "b")

	git1(t, r, "init", "-q", "libs/otra")
	escribe(t, r, map[string]string{"libs/otra/x": "x"})
	if aj, _, err = p.o.Dentro(ctx); err != nil || !slices.Equal(aj, []string{"libs/otra"}) {
		t.Errorf("%q %v", aj, err)
	}
	if _, err := p.o.Fotografiar(ctx); err == nil {
		t.Error("ha copiado un proyecto con otro repositorio dentro")
	}
}

// R-8 y RF-44: una carpeta sin git se copia igual, sin dependencias ni .env.
func TestSinGit(t *testing.T) {
	p := nueva(t, false)
	escribe(t, p.o.Raiz, map[string]string{"a.py": "a", "node_modules/x": "x", ".venv/bin/python": "p", ".env": "S=1", "sub/__pycache__/a.pyc": "c", "datos.csv": strings.Repeat("1,2\n", 1000)})
	p.lleva()
	p.present("a.py", "datos.csv")
	if n := p.o.Pesa(1 << 20); n < 4000 || n > 4100 {
		t.Errorf("pesa %d", n)
	}
	if n := p.o.Pesa(100); n <= 100 {
		t.Errorf("no avisa de que se pasa: %d", n)
	}
	p.o.Incluir = []string{".env"}
	p.lleva()
	p.present("a.py", "datos.csv", ".env")
	// Sin git no se sabe si vendor o target son dependencias: viajan, salvo el target de Cargo.
	escribe(t, p.o.Raiz, map[string]string{"vendor/lib.php": "v", "target/x": "t"})
	p.lleva()
	p.present("a.py", "datos.csv", ".env", "vendor/lib.php", "target/x")
	escribe(t, p.o.Raiz, map[string]string{"Cargo.toml": ""})
	p.lleva()
	if _, err := os.Stat(filepath.Join(p.d.Folder, "vendor/lib.php")); err != nil {
		t.Error(err)
	}
	if ex := p.o.excluye(ctx); !strings.Contains(ex, "target\n") || strings.Contains(ex, "vendor") {
		t.Errorf("%q", ex)
	}
}

// Un nombre con acentos escrito de otra forma, o con otras mayúsculas, llega una vez.
func TestNombresDelDisco(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("solo en discos que no distinguen mayúsculas")
	}
	p := nueva(t, true)
	r := p.o.Raiz
	escribe(t, r, map[string]string{"Informe.LOG": "i", ".gitignore": "*.log\n*.LOG\n", "cafe\u0301.txt": "c", "Carpeta/x": "x"})
	git1(t, r, "add", "-f", ".")
	os.Rename(filepath.Join(r, "Informe.LOG"), filepath.Join(r, "informe.log")) // en el índice sigue con el nombre viejo
	p.lleva()
	p.present(".gitignore", "informe.log", "cafe\u0301.txt", "Carpeta/x")
	os.Rename(filepath.Join(r, "Carpeta"), filepath.Join(r, "carpeta"))
	p.lleva()
	p.present(".gitignore", "informe.log", "cafe\u0301.txt", "carpeta/x")
}

// Los .env que git ignora se nombran si nadie los ha declarado (R-9 y R-13).
func TestSecretosSinDeclarar(t *testing.T) {
	for _, conGit := range []bool{true, false} {
		p := nueva(t, conGit)
		escribe(t, p.o.Raiz, map[string]string{".gitignore": ".env*\n!.env.example\nnode_modules\n", ".env.local": "x", "apps/web/.env": "x", ".env.example": "x",
			"node_modules/z/.env": "x", ".envrc": "x"})
		r := p.o.Secretos(ctx)
		slices.Sort(r)
		if !slices.Equal(r, []string{".env.local", "apps/web/.env"}) {
			t.Errorf("con git %v: %v", conGit, r)
		}
		p.o.Incluir = []string{"apps/web/.env", ".env.*"}
		if r = p.o.Secretos(ctx); len(r) != 0 {
			t.Errorf("con git %v, declarados: %v", conGit, r)
		}
	}
}

// También en una carpeta que git ignora entera, que él cuenta como una sola.
func TestSecretosEscondidos(t *testing.T) {
	p := nueva(t, true)
	escribe(t, p.o.Raiz, map[string]string{".gitignore": "config/local/\n.worktrees\n", "a": "a", "config/local/x/.env": "x", "config/local/y": "y", "config/local/node_modules/.env": "x",
		".worktrees/rama/.env": "x", ".worktrees/rama/.git": "gitdir: x",
		"otra/.gitignore": "x\n", "otra/x": "x", "otra/.env": "viaja"})
	if r := p.o.Secretos(ctx); !slices.Equal(r, []string{"config/local/x/.env"}) {
		t.Errorf("%v", r)
	}
}

// R-30: `build/` se abre si dentro está lo que se esperaba.
func TestAbrir(t *testing.T) {
	d := Destino{Folder: t.TempDir()}
	escribe(t, d.Folder, map[string]string{"build/client/a.js": "", "otra/x": "", "mezcla/dist/a": "", "mezcla/resto/b": "", "mezcla/node_modules/c": ""})
	if r := d.Abrir([]string{"build/", "otra/", "suelto"}, []string{"build/client"}); !slices.Equal(r, []string{"build/client/", "otra/", "suelto"}) {
		t.Errorf("%q", r)
	}
	if r := d.Abrir([]string{"mezcla/"}, []string{"mezcla/dist/"}); !slices.Equal(r, []string{"mezcla/dist/", "mezcla/resto/"}) {
		t.Errorf("%q", r)
	}
}

// La ficha recuerda dónde hay copias, para borrarlas cuando la carpeta ya no exista.
func TestFichas(t *testing.T) {
	p := nueva(t, true)
	escribe(t, p.o.Raiz, map[string]string{"a": "x"})
	p.lleva()
	for _, e := range []string{"k1", "k2", "k1"} {
		if err := p.o.Apuntar(ctx, e, "web-"+e); err != nil {
			t.Fatal(err)
		}
	}
	fs := Fichas(filepath.Dir(p.o.Almacen))
	if len(fs) != 1 || fs[0].Raiz != p.o.Raiz || len(fs[0].Copias) != 2 || fs[0].Copias["k2"] != "web-k2" || fs[0].Sobra() {
		t.Fatalf("%+v", fs)
	}
	if err := Compactar(ctx, p.o.Almacen); err != nil {
		t.Error(err)
	}
	if n := p.lleva(); n != 0 {
		t.Errorf("tras compactar viajan %d bytes", n)
	}
	// Una carpeta que no se puede leer no es una carpeta borrada.
	padre := filepath.Dir(p.o.Raiz)
	_ = os.Chmod(padre, 0)
	if fs[0].Sobra() && os.Getuid() != 0 {
		t.Error("no poder leerla no es que no exista")
	}
	_ = os.Chmod(padre, 0o700)
	if err := os.RemoveAll(p.o.Raiz); err != nil {
		t.Fatal(err)
	}
	if !fs[0].Sobra() {
		t.Error("borrada, sobra")
	}
	if err := fs[0].Olvidar(); err != nil || len(Fichas(filepath.Dir(p.o.Almacen))) != 0 {
		t.Errorf("no se olvida: %v", err)
	}
}

// R-8: un repositorio que git ignora, o el que hay en una carpeta sin git, no viajaría: si
// dentro hay tests, allí faltarían sin que nada fallara. Y sustituir una salida que lo es
// perdería lo que no se haya subido.
func TestRepositoriosQueNoSeVen(t *testing.T) {
	p := nueva(t, true)
	escribe(t, p.o.Raiz, map[string]string{".gitignore": "/api/\n/dist/\nnode_modules\n", "a": "a", "dist/index.html": "h", "build/x": "x"})
	for _, n := range []string{"api", "node_modules/x"} {
		git1(t, p.o.Raiz, "init", "-q", n)
	}
	aj, _, err := p.o.Dentro(ctx)
	if err != nil || !slices.Equal(aj, []string{"api"}) {
		t.Errorf("ignorado: %q %v", aj, err)
	}
	if p.o.ConRepo("dist") || p.o.ConRepo("no-esta") {
		t.Error("dist todavía no es un repositorio")
	}
	git1(t, p.o.Raiz, "init", "-q", "dist")
	if !p.o.ConRepo("dist") || !p.o.ConRepo(".") || p.o.ConRepo("build") {
		t.Error("no se ve el repositorio de dist")
	}

	q := nueva(t, false)
	escribe(t, q.o.Raiz, map[string]string{"web/test_a.py": "a", "api/tests/test_b.py": "b"})
	if aj, _, err = q.o.Dentro(ctx); err != nil || len(aj) != 0 {
		t.Errorf("sin repositorios: %q %v", aj, err)
	}
	git1(t, q.o.Raiz, "init", "-q", "api")
	if aj, _, err = q.o.Dentro(ctx); err != nil || !slices.Equal(aj, []string{"api"}) {
		t.Errorf("sin git: %q %v", aj, err)
	}
	if _, err := q.o.Fotografiar(ctx); err == nil {
		t.Error("ha copiado la carpeta sin uno de sus repositorios")
	}
}

// Con miles de rutas no se pueden pasar todas a git de una vez.
func TestMuchasRutas(t *testing.T) {
	p := nueva(t, true)
	escribe(t, p.o.Raiz, map[string]string{"datos/uno.json": "1", "datos/otro.json": "2", "dir/a/b": "3"})
	git1(t, p.o.Raiz, "add", ".")
	rutas := []string{"datos/uno.json", "dir/"}
	for i := range 14000 {
		rutas = append(rutas, fmt.Sprintf("datos/%s%d.json", strings.Repeat("n", 70), i))
	}
	for _, rs := range [][]string{rutas[:2], rutas} {
		if ns, err := p.o.Siguen(ctx, rs...); err != nil || !slices.Equal(ns, []string{"datos/uno.json", "dir/a/b"}) {
			t.Errorf("con %d rutas: %q %v", len(rs), ns, err)
		}
	}
}

// Ctrl-C mientras otro trun de la misma carpeta la está leyendo.
func TestCerrojoAtiende(t *testing.T) {
	p := nueva(t, true)
	release, err := p.o.git().cerrojo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	c, end := context.WithTimeout(ctx, 100*time.Millisecond)
	defer end()
	if _, err := p.o.Fotografiar(c); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v", err)
	}
}

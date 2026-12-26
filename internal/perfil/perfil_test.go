package perfil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"trun/internal/config"
)

func reglas() []Regla { return Reglas(config.PorDefecto(), nil) }

// CA-08: reescritura de flags. N = 4 núcleos concedidos.
func TestAjustar(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"scripts":{
		"test":"vitest run","test:jest":"NODE_ENV=test jest","test:py":"pytest -n auto",
		"test:fijo":"jest --maxWorkers=50%","test:doble":"tsc && jest","test:otro":"node test.js"}}`), 0o644)
	casos := []struct{ de, a string }{
		{"pytest -n auto", "pytest -n 4"},
		{"pytest -n4", "pytest -n4"},
		{"pytest -n8 tests/", "pytest -n4 tests/"},
		{"pytest -nauto", "pytest -n4"},
		{"pytest -n logical", "pytest -n 4"},
		{"pytest --numprocesses=8", "pytest --numprocesses=4"},
		{"pytest --numprocesses 8 -x", "pytest --numprocesses 4 -x"},
		{"pytest --numprocesses=auto", "pytest --numprocesses=4"},
		{"pytest tests/", "pytest tests/"},
		{"pytest -n 0", "pytest -n 0"},
		{"pytest -n 1 tests/db", "pytest -n 1 tests/db"},
		{"pytest -k nombre -n 16", "pytest -k nombre -n 4"},
		{"py.test -n auto", "py.test -n 4"},
		{".venv/bin/pytest -n auto", ".venv/bin/pytest -n 4"},
		{"uv run pytest -n auto", "uv run pytest -n 4"},
		{"uv run --with pytest-xdist pytest -n auto", "uv run --with pytest-xdist pytest -n 4"},
		{"uv run -m pytest -n auto", "uv run -m pytest -n 4"},
		{"poetry run pytest -n 8", "poetry run pytest -n 4"},
		{"python -m pytest -n auto", "python -m pytest -n 4"},
		{"python3.12 -X dev -m pytest -n auto", "python3.12 -X dev -m pytest -n 4"},
		{"FOO=1 pytest -n auto", "FOO=1 pytest -n 4"},
		{"env -u A FOO=1 pytest -n auto", "env -u A FOO=1 pytest -n 4"},
		{"time pytest -n auto", "time pytest -n 4"},
		{"nice -n 5 pytest -n auto", "nice -n 5 pytest -n 4"},
		{"timeout 60 pytest -n auto", "timeout 60 pytest -n 4"},
		{"timeout -k 5 60 uv run python -m pytest -n auto", "timeout -k 5 60 uv run python -m pytest -n 4"},
		{"pytest -n auto -- -n 9", "pytest -n 4 -- -n 9"},
		{"jest", "jest --maxWorkers=4"},
		{"jest -w 8", "jest -w 4"},
		{"jest -w=8", "jest -w=4"},
		{"jest --maxWorkers=50%", "jest --maxWorkers=4"},
		{"jest --maxWorkers 8 src", "jest --maxWorkers 4 src"},
		{"jest --runInBand", "jest --runInBand"},
		{"jest -i", "jest -i"},
		{"pnpm jest -w 8", "pnpm jest -w 4"},
		{"pnpm exec jest", "pnpm exec jest --maxWorkers=4"},
		{"yarn jest src/a", "yarn jest src/a --maxWorkers=4"},
		{"npx vitest run", "npx vitest run --maxWorkers=4"},
		{"npx --yes vitest run --maxWorkers=2", "npx --yes vitest run --maxWorkers=2"},
		{"vitest run src -- --flag", "vitest run src --maxWorkers=4 -- --flag"},
		{"vitest run --no-file-parallelism", "vitest run --no-file-parallelism"},
		{"npx playwright test", "npx playwright test --workers=4"},
		{"playwright test -j 8", "playwright test -j 4"},
		{"playwright test --workers=1", "playwright test --workers=1"},
		{"playwright install", "playwright install"},
		{"flutter test", "flutter test --concurrency=4"},
		{"flutter test -j 6", "flutter test -j 4"},
		{"flutter test --concurrency=12 test/a_test.dart", "flutter test --concurrency=4 test/a_test.dart"},
		{"flutter build apk", "flutter build apk"},
		{"dart test -j8", "dart test -j4"},
		{"pytest --version", "pytest --version"},
		{"tsc --noEmit", "tsc --noEmit"},
		{"npm test", "npm test -- --maxWorkers=4"},
		{"npm run test:jest", "npm run test:jest -- --maxWorkers=4"},
		{"pnpm test", "pnpm test --maxWorkers=4"},
		{"npm test -- src/a", "npm test -- src/a"},
		{"npm run test:fijo", "npm run test:fijo"},
		{"npm run test:doble", "npm run test:doble -- --maxWorkers=4"},
		{"npm run test:py", "npm run test:py"},
		{"npm run test:otro", "npm run test:otro"},
		{"python -c pytest", "python -c pytest"},
		{"venv/bin/python manage.py test --noinput --parallel 6 apps", "venv/bin/python manage.py test --noinput --parallel 4 apps"},
		{"python -W ignore manage.py test --parallel=auto", "python -W ignore manage.py test --parallel=4"},
		{"./manage.py test --parallel --noinput", "./manage.py test --parallel --noinput"},
		{"python manage.py test --parallel 1", "python manage.py test --parallel 1"},
		{"python manage.py test apps.web", "python manage.py test apps.web"},
		{"python manage.py migrate --parallel 6", "python manage.py migrate --parallel 6"},
		{"ffmpeg -n auto", "ffmpeg -n auto"},
	}
	if len(casos) < 40 {
		t.Fatal("CA-08 pide al menos 40 casos")
	}
	for _, c := range casos {
		argv := strings.Fields(c.de)
		if got := strings.Join(Clasificar(reglas(), argv, dir).Ajustar(argv, 4), " "); got != c.a {
			t.Errorf("%-45s → %s\n%48s %s", c.de, got, "esperado", c.a)
		}
	}
}

func TestClasificar(t *testing.T) {
	n := 8
	g := config.PorDefecto()
	g.Perfiles = map[string]config.Perfil{
		"script": {Patrones: []string{"python scripts/heavy_*.py", "ffmpeg *"}},
		"video":  {Patrones: []string{"HandBrakeCLI"}, Nucleos: &n},
	}
	p := &config.Proyecto{Perfiles: map[string]config.Perfil{"test": {Patrones: []string{"make check"}, Nucleos: &n, VueltaLocal: "prohibir"}}}
	rs := Reglas(g, p)
	casos := []struct {
		cmd, perfil string
		pesado      bool
	}{
		{"pytest", "test", true}, {"cargo test", "script", false},
		{"python3 scripts/heavy_a.py --x", "script", true},
		{"uv run python scripts/heavy_b.py", "script", true},
		{"python scripts/ligero.py", "script", false},
		{"ffmpeg -i a b", "script", true}, {"HandBrakeCLI -i x", "video", true},
		{"make check", "test", true}, {"make", "script", false},
		{"next build", "build", true}, {"npx next build", "build", true},
		{"next dev", "interactivo", false}, {"vite", "interactivo", false}, {"vite build", "build", true},
		{"vitest --watch", "interactivo", false}, {"vitest watch", "interactivo", false}, {"vitest run", "test", true},
		{"tsc -w", "interactivo", false}, {"tsc -p .", "build", true},
		{"npm run test:watch", "interactivo", false}, {"npm run test:unit", "test", true},
		{"npm --prefix web run build", "build", true}, {"pnpm --filter web build", "build", true}, {"pnpm -C web test", "test", true},
		{"npm install", "script", false}, {"npm run dev", "interactivo", false}, {"yarn build", "build", true},
		{"flutter run", "interactivo", false}, {"flutter test", "test", true}, {"flutter pub get", "script", false},
		{"pytest --help", "script", false}, {"jest --watch=false", "test", true},
		{"venv/bin/python manage.py test apps.web", "test", true}, {"SECRET_KEY=x ENVIRONMENT=local python3 manage.py test", "test", true},
		{"python backend/manage.py test", "test", true}, {"uv run manage.py test", "test", true}, {"django-admin test", "test", true}, {"python -m django test", "test", true},
		{"python manage.py migrate", "script", false}, {"python manage.py runserver", "script", false}, {"python manage.py test --help", "script", false},
	}
	for _, c := range casos {
		k := Clasificar(rs, strings.Fields(c.cmd), t.TempDir())
		if k.Nombre != c.perfil || k.Pesado != c.pesado {
			t.Errorf("%s → %s pesado=%v; esperado %s %v", c.cmd, k.Nombre, k.Pesado, c.perfil, c.pesado)
		}
	}
	if k := Clasificar(rs, []string{"bash", "-lc", "cd x && pytest -n auto"}, "/"); k.Nombre != "test" || !k.Pesado {
		t.Errorf("bash -lc: %+v", k)
	}
	if k := Clasificar(rs, []string{"pytest"}, "/"); k.Nucleos != 8 || k.VueltaLocal != "prohibir" {
		t.Errorf("el repo debe sobrescribir el perfil: %+v", k.Regla)
	}
}

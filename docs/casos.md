# Mapa de casos: qué va a otro equipo y qué viaja

Para saber de un vistazo qué hace trun con cada tipo de comando, y para apuntar lo que todavía no sabe resolver. Las
reglas están en `docs/specs/0003-trabajos-en-otros-equipos.md`; si algo no coincide, mandan ellas. La tabla 1 la
comprueba `go test -count=1 ./internal/perfil -run TestMapaDeCasos`: si trun cambia de respuesta, la prueba falla.

## 1. Por tipo de comando

«Donde haya sitio» es cualquier equipo; «aquí» es el equipo donde se lanza, con el motivo. La salida y el código de
salida vuelven siempre; la última columna dice qué ficheros vuelven además.

| Comando | Tipo | Dónde corre | Ficheros que vuelven |
|---|---|---|---|
| `npx vitest run` | test | donde haya sitio | ninguno |
| `npm test` | test | donde haya sitio | ninguno |
| `npx jest` | test | donde haya sitio | ninguno |
| `pytest -n auto` | test | donde haya sitio | ninguno |
| `flutter test` | test | donde haya sitio | ninguno |
| `venv/bin/python manage.py test` | test | donde haya sitio | ninguno |
| `npx playwright test` | test | donde haya sitio | ninguno |
| `npx vitest run --coverage` | test | donde haya sitio | `coverage/` |
| `pytest --junitxml=informe.xml` | test | donde haya sitio | `informe.xml` |
| `npx vitest run -u` | test | aquí: reescribe ficheros del proyecto | ninguno |
| `npx vitest run --changed` | test | aquí: mira el historial de git | ninguno |
| `npx vitest run --config /tmp/otra.mjs` | test | aquí: nombra una ruta de fuera del proyecto | ninguno |
| `npx vitest watch` | interactivo | aquí: se queda esperando cambios | ninguno |
| `npm run dev` | interactivo | aquí: es un servidor de desarrollo | ninguno |
| `npx next build` | build | donde haya sitio | `.next` |
| `npx vite build` | build | donde haya sitio | `dist` |
| `npx tsc --noEmit` | build | donde haya sitio | ninguno |
| `npx vue-tsc --noEmit` | build | donde haya sitio | ninguno |
| `npx tsc` | build | aquí: trun no sabe qué ficheros deja | ninguno |
| `flutter build web` | build | aquí: trun no sabe qué ficheros deja | ninguno |
| `npx eslint src` | script | aquí: trun no sabe qué ficheros deja | ninguno |
| `npx eslint --fix src` | script | aquí: reescribe ficheros del proyecto | ninguno |
| `go test ./...` | script | aquí: trun no sabe qué ficheros deja | ninguno |
| `make test` | script | aquí: trun no sabe qué ficheros deja | ninguno |
| `node scripts/tarea.mjs` | script | aquí: trun no sabe qué ficheros deja | ninguno |
| `bash scripts/puerta.sh` | script | aquí: trun no sabe qué ficheros deja | ninguno |
| `bash /tmp/suelto.sh` | script | aquí: nombra una ruta de fuera del proyecto | ninguno |

- Un script de `npm run`, `pnpm` o `yarn` cuenta como los comandos que lleva dentro: basta uno que trun no conozca para
  que se quede.
- «Trun no sabe qué ficheros deja» se arregla declarándolo en el `.trun.toml` del proyecto: `salidas = ["dist"]`, o
  `salidas = []` si no deja nada.
- Aunque pueda salir, un trabajo que suele durar menos de 20 s se queda donde se lanza si hay sitio (R-4).

## 2. Qué viaja con el trabajo

| Qué | ¿Viaja? | Qué hacer si hace falta | Regla |
|---|---|---|---|
| Código sin commitear y ficheros nuevos | sí, tal como están en el disco | nada | R-10 |
| Historial de git | no; trun detecta las opciones que lo miran, no un script que lo haga por dentro | `--local --reason "…"` y no declarar `salidas` | R-8, R-11 |
| Lo que git ignora | no | `incluir` en `[copia]` | R-13 |
| `.env` que git ignora | no; con un build, el trabajo se queda; con un test, sale y el resumen lo dice si falla | `incluir` en `[copia]` | R-9, R-13 |
| Variables de la terminal | solo idioma, zona horaria, color y las escritas en el comando | `variables` en `[copia]`: en `.trun.toml`, o en `~/.trun/config.toml` para todos los proyectos | R-13 |
| Dependencias (`node_modules`, `.venv` o `venv`) | no: allí se instalan con el lockfile o `requirements*.txt`, y el entorno de Python se llama como en el comando | `instalar` en `[dependencias]` | R-14 |
| Cachés de `node_modules/.cache` | no | que el comando no dependa de ellas | R-12 |
| Programas (node, flutter, docker…) | no: va a un equipo que los tenga | instalarlos allí | R-3, R-21 |
| Datos por la entrada estándar | no: el trabajo se queda | `< /dev/null` si el comando no los lee | R-8 |
| Submódulos u otro repositorio dentro | no: el trabajo se queda | nada | R-8 |
| Base de datos y servidores en `localhost` | no, y trun no lo detecta | si lo dice una variable, ponerla en `se_quedan` de `~/.trun/config.toml` (en voltia, `TEST_USE_POSTGRES`); si no, `--local --reason "…"` | R-8, RF-08 |
| Navegadores de Playwright | no, y trun no lo detecta: si faltan, falla allí y se repite aquí | instalarlos allí | R-20 |

## 3. Si allí sale mal

| Qué pasa | Qué hace trun | Regla |
|---|---|---|
| Falta un programa o no se instalan las dependencias | va al siguiente equipo y ese queda marcado para el proyecto | R-21 |
| Un test o un build falla allí por primera vez | se repite aquí y vale lo de aquí | R-20 |
| Allí falla y aquí pasa | ese equipo deja de recibir ese runner del proyecto, 24 horas como mucho | R-20 |
| El runner ni arranca allí, o es Playwright | deja de recibir solo ese comando | R-20 |
| Se corta la conexión | un test o un build se relanza una vez; un script termina con 76 y no se repite | R-24, R-25 |

## 4. Apuntados: sin resolver todavía

Medidos el 26/12/2026 sobre 1.114 trabajos lanzados en el Ubuntu. Las horas son de CPU.

| Caso | Trabajos | Horas | Qué pasa hoy | Qué falta |
|---|---|---|---|---|
| Script entero de fuera del proyecto | 183 | 31,9 | se queda, con lo que lleve dentro | que los agentes pongan `trun` en cada comando de dentro (instrucciones globales desde el 26/12) |
| Puerta de calidad (`harness gate feature`) | 20 | 11,8 | se queda, y debe quedarse: probado en el Mac, `ratchets` y `duplication-diff` salen en verde sin comparar con `main`. Lanzada con otro script, el hook no la ve y corre sin turno | que el arnés lance con trun cada paso pesado, en vez de la puerta entera |
| Playwright de multitienda | 90 | 3,8 | se lanza con `--local`: en el Mac fallan 21 páginas de 1.102, 10 por el teclado de macOS. El de voltia ya sale | estudiar las otras 11 y separar en otra orden las que dependen del equipo |
| Trabajo lanzado desde un script que se lee por la entrada estándar | 19 | 1,2 | se queda: parece que recibe datos | decidir si trun puede distinguirlo; hoy, `< /dev/null` |
| Carpeta recién creada, sin dependencias | 1 | 0 | si le toca aquí, falla: trun solo instala dependencias en los otros equipos | decidir si trun avisa de que faltan |
| ESLint y comprobar tipos con un script propio | 8 | 0,3 | se queda: no se sabe qué deja | ESLint sin `--fix` podría ser un caso conocido de R-9 |

## 5. Cómo se añade un caso

1. `trun --dry-run <comando>` dice dónde iría y por qué. El motivo de los ya lanzados está en el historial del panel.
2. Si no está en la tabla 1, se apunta en la 4 con lo que pesa: así se decide antes lo que más descarga.
3. Al resolverlo, primero la regla (0003 y `docs/SPEC.md`), después el código, y la fila pasa a la tabla 1.

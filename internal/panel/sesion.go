package panel

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"trun/internal/config"
)

// Quién puede entrar (R-1 y R-21). La persona abre el panel con `trun panel`, que da un
// código de un solo uso; el navegador lo cambia por una llave. Los programas usan el token
// de ~/.trun/token, que no vale para lo que es de una persona.

const (
	duraCodigo = 30 * time.Second
	duraSesion = 30 * 24 * time.Hour
	maxSesion  = 20

	CabeceraSesion = "X-Trun-Sesion"
	CabeceraToken  = "X-Trun-Token"
)

type quien int

const (
	nadie quien = iota
	programa
	persona
)

// llaves guarda las sesiones abiertas: en el disco, solo su huella.
type llaves struct {
	mu       sync.Mutex
	codigos  map[string]time.Time // huella → cuándo caduca
	sesiones map[string]int64
	token    string
	fin      map[string][]chan struct{} // lo que hay que cortar al cerrar una sesión
}

func huella(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func rutaSesiones() string { return config.Ruta("sesiones.json") }
func rutaToken() string    { return config.Ruta("token") }

func abrirLlaves() (*llaves, error) {
	l := &llaves{codigos: map[string]time.Time{}, sesiones: map[string]int64{}, fin: map[string][]chan struct{}{}}
	if b, err := os.ReadFile(rutaSesiones()); err == nil {
		_ = json.Unmarshal(b, &l.sesiones)
	}
	if l.sesiones == nil {
		l.sesiones = map[string]int64{}
	}
	b, err := os.ReadFile(rutaToken())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if l.token = strings.TrimSpace(string(b)); len(l.token) < 20 {
		l.token = rand.Text() + rand.Text()
		if err := config.EscribirAtomico(rutaToken(), []byte(l.token+"\n"), 0o600); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// codigo da uno nuevo, que vale una vez y durante medio minuto.
func (l *llaves) codigo() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	ahora := time.Now()
	maps.DeleteFunc(l.codigos, func(_ string, t time.Time) bool { return ahora.After(t) })
	c := rand.Text()
	l.codigos[huella(c)] = ahora.Add(duraCodigo)
	return c
}

// entrar cambia un código por una llave.
func (l *llaves) entrar(codigo string) (llave string, vence time.Time, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h, ahora := huella(codigo), time.Now()
	t, hay := l.codigos[h]
	delete(l.codigos, h)
	if !hay || ahora.After(t) {
		return "", vence, false
	}
	maps.DeleteFunc(l.sesiones, func(_ string, v int64) bool { return v < ahora.UnixMilli() })
	for len(l.sesiones) >= maxSesion { // la más vieja deja sitio
		vieja := ""
		for k, v := range l.sesiones {
			if vieja == "" || v < l.sesiones[vieja] {
				vieja = k
			}
		}
		l.quitar(vieja)
	}
	llave, vence = rand.Text()+rand.Text(), ahora.Add(duraSesion)
	l.sesiones[huella(llave)] = vence.UnixMilli()
	return llave, vence, l.guardar() == nil
}

func (l *llaves) guardar() error {
	b, _ := json.Marshal(l.sesiones)
	return config.EscribirAtomico(rutaSesiones(), b, 0o600)
}

// quitar con l.mu tomado.
func (l *llaves) quitar(h string) {
	delete(l.sesiones, h)
	for _, c := range l.fin[h] {
		close(c)
	}
	delete(l.fin, h)
}

func (l *llaves) salir(llave string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.quitar(huella(llave))
	return l.guardar()
}

// alSalir da un canal que se cierra si esa sesión se cierra.
func (l *llaves) alSalir(llave string) (c chan struct{}, olvidar func()) {
	h := huella(llave)
	c = make(chan struct{})
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fin[h] = append(l.fin[h], c)
	return c, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		for i, x := range l.fin[h] {
			if x == c {
				l.fin[h] = append(l.fin[h][:i], l.fin[h][i+1:]...)
				break
			}
		}
		if len(l.fin[h]) == 0 {
			delete(l.fin, h)
		}
	}
}

func (l *llaves) de(r *http.Request) quien {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := r.Header.Get(CabeceraSesion); s != "" && l.sesiones[huella(s)] > time.Now().UnixMilli() {
		return persona
	}
	if t := r.Header.Get(CabeceraToken); t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(l.token)) == 1 {
		return programa
	}
	return nadie
}

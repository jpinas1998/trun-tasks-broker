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
	codeTTL    = 30 * time.Second
	sessionTTL = 30 * 24 * time.Hour
	maxSession = 20

	HeaderSession = "X-Trun-Sesion"
	HeaderToken   = "X-Trun-Token"
)

type who int

const (
	nobody who = iota
	program
	person
)

// llaves guarda las sesiones abiertas: en el disco, solo su huella.
type tokens struct {
	mu       sync.Mutex
	codes    map[string]time.Time // huella → cuándo caduca
	sessions map[string]int64
	token    string
	end      map[string][]chan struct{} // lo que hay que cortar al cerrar una sesión
}

func fingerprint(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func sessionsPath() string { return config.Path("sesiones.json") }
func tokenPath() string    { return config.Path("token") }

func openKeys() (*tokens, error) {
	l := &tokens{codes: map[string]time.Time{}, sessions: map[string]int64{}, end: map[string][]chan struct{}{}}
	if b, err := os.ReadFile(sessionsPath()); err == nil {
		_ = json.Unmarshal(b, &l.sessions)
	}
	if l.sessions == nil {
		l.sessions = map[string]int64{}
	}
	b, err := os.ReadFile(tokenPath())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if l.token = strings.TrimSpace(string(b)); len(l.token) < 20 {
		l.token = rand.Text() + rand.Text()
		if err := config.WriteAtomic(tokenPath(), []byte(l.token+"\n"), 0o600); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// codigo da uno nuevo, que vale una vez y durante medio minuto.
func (l *tokens) code() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	maps.DeleteFunc(l.codes, func(_ string, t time.Time) bool { return now.After(t) })
	c := rand.Text()
	l.codes[fingerprint(c)] = now.Add(codeTTL)
	return c
}

// entrar cambia un código por una llave.
func (l *tokens) enter(code string) (token string, expires time.Time, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h, now := fingerprint(code), time.Now()
	t, present := l.codes[h]
	delete(l.codes, h)
	if !present || now.After(t) {
		return "", expires, false
	}
	maps.DeleteFunc(l.sessions, func(_ string, v int64) bool { return v < now.UnixMilli() })
	for len(l.sessions) >= maxSession { // la más vieja deja sitio
		oldOne := ""
		for k, v := range l.sessions {
			if oldOne == "" || v < l.sessions[oldOne] {
				oldOne = k
			}
		}
		l.takeOff(oldOne)
	}
	token, expires = rand.Text()+rand.Text(), now.Add(sessionTTL)
	l.sessions[fingerprint(token)] = expires.UnixMilli()
	return token, expires, l.save() == nil
}

func (l *tokens) save() error {
	b, _ := json.Marshal(l.sessions)
	return config.WriteAtomic(sessionsPath(), b, 0o600)
}

// quitar con l.mu tomado.
func (l *tokens) takeOff(h string) {
	delete(l.sessions, h)
	for _, c := range l.end[h] {
		close(c)
	}
	delete(l.end, h)
}

func (l *tokens) leave(token string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.takeOff(fingerprint(token))
	return l.save()
}

// alSalir da un canal que se cierra si esa sesión se cierra.
func (l *tokens) onLeave(token string) (c chan struct{}, forget func()) {
	h := fingerprint(token)
	c = make(chan struct{})
	l.mu.Lock()
	defer l.mu.Unlock()
	l.end[h] = append(l.end[h], c)
	return c, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		for i, x := range l.end[h] {
			if x == c {
				l.end[h] = append(l.end[h][:i], l.end[h][i+1:]...)
				break
			}
		}
		if len(l.end[h]) == 0 {
			delete(l.end, h)
		}
	}
}

func (l *tokens) de(r *http.Request) who {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := r.Header.Get(HeaderSession); s != "" && l.sessions[fingerprint(s)] > time.Now().UnixMilli() {
		return person
	}
	if t := r.Header.Get(HeaderToken); t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(l.token)) == 1 {
		return program
	}
	return nobody
}

// Package panel is the web panel: the API of 7.3 and the screens, which are inside the program
// (docs/specs/0004-panel.md). It is served by trund, only on 127.0.0.1.
package panel

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/internal/daemon"
	"trun/internal/sistema"
	"trun/internal/version"
)

//go:embed web
var web embed.FS

func init() { daemon.Panel = ServeAll }

type panel struct {
	d   *daemon.Daemon
	ctx context.Context
	l   *tokens
	inV *liveView
	v   linkMsg

	mu        sync.Mutex
	port      int    // the one it listens on; 0 if it cannot
	busy      string // why not
	downloads map[string]download
}

// ServeAll serves until ctx ends. If the port is taken, it keeps trying: trun works just the
// same without a panel.
func ServeAll(ctx context.Context, d *daemon.Daemon) func() (string, error) {
	l, err := openKeys()
	if err != nil {
		d.Log("el panel no se puede abrir: %v", err)
		return func() (string, error) { return "", fmt.Errorf("el panel no se puede abrir: %w", err) }
	}
	p := &panel{d: d, ctx: ctx, l: l, downloads: map[string]download{}}
	p.inV = newLiveView(ctx, d)
	ready := make(chan struct{})
	go p.listen(ready)
	return func() (string, error) {
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.port == 0 {
			return "", errors.New(p.busy)
		}
		return fmt.Sprintf("http://127.0.0.1:%d/#c=%s", p.port, l.code()), nil
	}
}

// listen opens the port the configuration says, and changes it if it changes.
func (p *panel) listen(ready chan struct{}) {
	s := &http.Server{Handler: p.paths(), ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return p.ctx }}
	defer s.Close()
	var hears net.Listener
	before, said := 0, ""
	for {
		if n := p.d.PanelPort(); n != before {
			newOne, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", n))
			p.mu.Lock()
			switch {
			case err == nil:
				if hears != nil {
					hears.Close()
				}
				hears, before, p.port, p.busy = newOne, n, n, ""
				go func() { _ = s.Serve(newOne) }()
				p.d.Log("panel en http://127.0.0.1:%d", n)
			case errors.Is(err, syscall.EADDRINUSE):
				q := ""
				if x := system.WhoListens(n); x != "" {
					q = " por " + x
				}
				p.busy = fmt.Sprintf("el puerto %d, el del panel, está ocupado%s. Cierra ese programa o elige otro con `trun config set panel.puerto %d`", n, q, n+100)
			default:
				p.busy = fmt.Sprintf("no se puede abrir el puerto %d, el del panel: %v", n, err)
			}
			if err != nil && before == 0 {
				p.port = 0
			}
			if p.busy != "" && p.busy != said {
				p.d.Log("%s", p.busy)
			}
			said = p.busy
			p.mu.Unlock()
		}
		if ready != nil {
			close(ready)
			ready = nil
		}
		select {
		case <-p.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

const policy = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// paths puts in front of everything what protects the panel: that the request comes from this
// machine, with its address, and from a page of its own.
func (p *panel) paths() http.Handler {
	api := p.api()
	staying := http.NewServeMux()
	p.static(staying)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", policy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if !p.fromHere(r) {
			failWith(w, http.StatusForbidden, "", "esta dirección no es la del panel")
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			staying.ServeHTTP(w, r)
			return
		}
		h.Set("Cache-Control", "no-store")
		if q := p.l.de(r); q == nobody && r.URL.Path != "/api/session" {
			failWith(w, http.StatusUnauthorized, "sin_sesion", "abre el panel con `trun panel`")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		api.ServeHTTP(w, r)
	})
}

// fromHere rules out websites that point a name of theirs to 127.0.0.1 and requests made by
// another page, also from another port.
func (p *panel) fromHere(r *http.Request) bool {
	n, port, err := net.SplitHostPort(r.Host)
	if err != nil || n != "127.0.0.1" && n != "localhost" {
		return false
	}
	p.mu.Lock()
	fine := port == strconv.Itoa(p.port)
	p.mu.Unlock()
	o := r.Header.Get("Origin")
	return fine && (o == "" || o == "http://"+r.Host)
}

// static serves the screens. They carry no data: that is why they do not ask for the session.
func (p *panel) static(m *http.ServeMux) {
	root, _ := fs.Sub(web, "web")
	mark := `"` + version.Full() + `"`
	file := func(w http.ResponseWriter, r *http.Request, n string) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", mark)
		http.ServeFileFS(w, r, root, n)
	}
	html, _ := fs.ReadFile(root, "panel.html")
	html = bytes.Replace(html, []byte("VERSION"), []byte(version.Full()), 1) // to know whether it has become old
	began := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(html)
	}
	for _, x := range []string{"/{$}", "/historial", "/equipos", "/equipos/{equipo}", "/trabajos/{equipo}/{id}", "/ajustes", "/vincular"} {
		m.HandleFunc("GET "+x, began)
	}
	m.HandleFunc("GET /descarga/{codigo}", p.downloadFrom)
	m.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		n := strings.TrimPrefix(r.URL.Path, "/")
		if st, err := fs.Stat(root, n); err != nil || st.IsDir() || n == "panel.html" {
			http.NotFound(w, r)
			return
		}
		file(w, r, n)
	})
}

func reply(w http.ResponseWriter, v any) {
	if v == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func failWith(w http.ResponseWriter, state int, code, text string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(state)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": text, "codigo": code})
}

var states = map[string]int{daemon.NotThere: http.StatusNotFound, daemon.Deleted: http.StatusGone, daemon.SinConexion: http.StatusServiceUnavailable}

// fails translates an error of the service to HTTP.
func fails(w http.ResponseWriter, err error) {
	var f *daemon.Failure
	switch {
	case errors.Is(err, daemon.ErrPerson):
		failWith(w, http.StatusForbidden, "persona", "esto solo puede hacerlo una persona, desde el panel o un terminal")
	case errors.As(err, &f) && states[f.Code] != 0:
		failWith(w, states[f.Code], f.Code, f.TextLine)
	default:
		failWith(w, http.StatusBadRequest, "", err.Error())
	}
}

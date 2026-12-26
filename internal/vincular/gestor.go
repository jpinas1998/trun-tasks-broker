// Package vincular une y separa tus equipos y mantiene la conexión entre ellos
// (0002, R-4 a R-24). No sabe de terminal ni de HTTP: lo usan la consola y el panel.
package vincular

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/internal/canal"
	"trun/internal/config"
	"trun/internal/grupo"
	"trun/internal/red"
)

// Protocolo entre equipos. Sube cuando deja de entenderse con el anterior.
const Protocolo = 1

const (
	esperaAceptar = 5 * time.Minute  // R-26
	probarWifi    = 30 * time.Second // R-21
	reintento     = 8 * time.Second
)

// Gestor lleva el grupo de este equipo.
type Gestor struct {
	Dir     string // ~/.trun
	Version string
	Fabrica grupo.Fabrica
	Log     func(string, ...any)

	// Lo que cuenta de este equipo en cada latido, y qué hacer con lo de los demás.
	Estado    func() any
	AlLatido  func(clave string, estado json.RawMessage)
	AlMensaje func(clave, tipo string, cuerpo json.RawMessage)
	AlCambiar func()                        // cambió el grupo: equipos, orden o ajustes
	AlCaer    func(clave string)            // se perdió la conexión con un equipo
	Atender   func(*canal.Enlace, Cabecera) // abre un trabajo o una copia
	Borrar    func()                        // borrar las copias de código de los demás
	AlSalir   func()                        // este equipo ya no es de su grupo
	Instalar  http.Handler                  // la línea de R-1

	// En las pruebas se cambian: lo normal es preguntar a Tailscale y al sistema.
	Cuenta func(context.Context) red.Cuenta
	Quien  func(context.Context, string) (red.Nodo, error)
	Local  func(puerto int) red.Local
	Nombre string                  // si Tailscale no da otro
	Ocupa  func(puerto int) string // qué programa tiene cogido el puerto
	Plazo  time.Duration           // para aceptar una vinculación

	id       *canal.Identidad
	servidor *canal.Servidor
	yo       string
	ctx      context.Context

	mu        sync.Mutex
	m         memoria
	antes     map[string]grupo.Antes // por vinculación (R-10)
	puerto    int
	fallo     error // el puerto no se pudo abrir
	cuenta    red.Cuenta
	local     red.Local
	controles map[string]*control
	persigue  map[string]chan struct{} // un aviso para volver a probar ya
	esperan   map[string]chan *canal.Enlace
	pedidas   map[string]*Solicitud
	uno       chan struct{}          // una vinculación a la vez
	abiertos  map[*canal.Enlace]bool // trabajos y copias: se cortan si el otro deja el grupo
	ajenos    map[string]bool        // están en el grupo, pero ellos aún no conocen a este

	abriendo sync.Mutex // de una en una: abrir el puerto
}

// memoria es grupo.json: el documento del grupo y lo que es solo de este equipo.
type memoria struct {
	Doc        *grupo.Doc          `json:"doc"`
	Instalador string              `json:"instalador,omitempty"` // el equipo que lo instaló (R-26)
	Estrenado  bool                `json:"estrenado,omitempty"`  // ya se ha vinculado alguna vez
	Cerrado    bool                `json:"cerrado,omitempty"`    // «No he sido yo»: no acepta hasta vincular desde aquí
	Vistos     []string            `json:"vistos,omitempty"`     // avisos que alguien cerró
	Despedidas map[string][]string `json:"despedidas,omitempty"` // a quién falta decirle que este salió
	Avisos     []Aviso             `json:"avisos,omitempty"`
	Ultimo     *grupo.Doc          `json:"ultimo,omitempty"` // el grupo del que salió, para la despedida
}

// Aviso que se queda hasta que una persona lo cierra.
type Aviso struct {
	ID     string `json:"id"`
	Tipo   string `json:"tipo"` // vinculado, solicitud, desvinculado
	Equipo string `json:"equipo,omitempty"`
	Quien  string `json:"quien,omitempty"`
	Union  string `json:"union,omitempty"`
	Cuando int64  `json:"cuando"`
}

const (
	AvisoVinculado    = "vinculado"
	AvisoSolicitud    = "solicitud"
	AvisoDesvinculado = "desvinculado"
)

// Solicitud es otro equipo de la cuenta que pide vincularse con este.
type Solicitud struct {
	Clave, Nombre string
	desde         time.Time
	respuesta     chan bool
}

func azar(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (g *Gestor) ruta(n string) string { return filepath.Join(g.Dir, n) }

// Preparar lee la clave y el grupo, sin tocar la red. ajustes son los comunes de
// config.toml: si alguno cambió con trun parado, vale como un cambio hecho ahora.
func (g *Gestor) Preparar(ctx context.Context, puerto int, ajustes, antes map[string]string) error {
	if g.Cuenta == nil {
		g.Cuenta = red.MiCuenta
	}
	if g.Quien == nil {
		g.Quien = red.Quien
	}
	if g.Local == nil {
		g.Local = red.AquiLocal
	}
	if g.Plazo == 0 {
		g.Plazo = esperaAceptar
	}
	id, err := canal.Identificar(g.ruta("clave"))
	if err != nil {
		return err
	}
	g.id, g.yo, g.ctx, g.puerto = id, id.Clave, ctx, puerto
	g.controles, g.persigue = map[string]*control{}, map[string]chan struct{}{}
	g.esperan, g.pedidas, g.uno = map[string]chan *canal.Enlace{}, map[string]*Solicitud{}, make(chan struct{}, 1)
	g.antes, g.abiertos, g.ajenos = map[string]grupo.Antes{}, map[*canal.Enlace]bool{}, map[string]bool{}
	if b, err := os.ReadFile(g.ruta("grupo.antes.json")); err == nil {
		_ = json.Unmarshal(b, &g.antes)
	}
	b, err := os.ReadFile(g.ruta("grupo.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err // un fallo del disco no puede dejar a este equipo sin su grupo
	}
	if err == nil {
		err = json.Unmarshal(b, &g.m)
	}
	switch {
	case err == nil && g.m.Doc != nil:
		g.m.Doc = g.m.Doc.Clonar()
	case err != nil && !errors.Is(err, os.ErrNotExist):
		// Lo que no se entiende no se pisa sin más: se aparta para poder mirarlo.
		g.Log("grupo.json no se puede leer (%v): se aparta y este equipo empieza solo", err)
		_ = os.Rename(g.ruta("grupo.json"), g.ruta("grupo.roto.json"))
		g.m = memoria{}
	}
	if g.m.Doc == nil || g.m.Doc.Equipos[g.yo] == nil {
		g.m.Doc = grupo.Nuevo(g.yo, g.Nombre, g.ficha(red.Cuenta{}, red.Local{}))
		g.m.Doc.Equipos[g.yo].Nace = time.Now().UnixMilli()
	}
	for k, v := range ajustes {
		if a, ok := g.m.Doc.Ajustes[k]; !ok {
			g.m.Doc.Ajustes[k] = grupo.Dato[string]{V: v}
		} else if a.V != v && antes[k] != v {
			g.m.Doc.Ajustar(g.yo, k, v)
		}
	}
	if b, err := os.ReadFile(g.ruta("instalador")); err == nil {
		g.m.Instalador = strings.TrimSpace(string(b))
	}
	g.servidor = &canal.Servidor{ID: id, Reconoce: g.reconoce, Quien: g.Quien, Atender: g.llega, Instalar: g.Instalar}
	g.mu.Lock()
	g.guardar()
	g.mu.Unlock()
	return nil
}

// Arrancar abre el puerto y busca a los demás. Sigue hasta que termina el ctx de
// Preparar.
func (g *Gestor) Arrancar() {
	g.mirarRed(true)
	g.repartir(false)
	go g.vigilarRed()
	go g.despedirse()
}

func (g *Gestor) ficha(c red.Cuenta, l red.Local) grupo.Ficha {
	f := grupo.Ficha{Sistema: red.Sistema(), Arq: runtime.GOARCH, Nucleos: config.Logicos(), Nodo: c.Yo.ID, Direcciones: slices.Clone(l.Direcciones)}
	for _, ip := range c.Yo.IPs {
		if strings.Contains(ip, ".") {
			f.Direcciones = append(f.Direcciones, net.JoinHostPort(ip, strconv.Itoa(g.puerto)))
		}
	}
	return f
}

// Yo es la clave de este equipo.
func (g *Gestor) Yo() string { return g.yo }

// Doc es una copia de lo que sabe este equipo del grupo.
func (g *Gestor) Doc() *grupo.Doc {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.m.Doc.Clonar()
}

// guardar escribe grupo.json. Con g.mu tomado.
func (g *Gestor) guardar() {
	b, err := json.MarshalIndent(g.m, "", " ")
	if err == nil {
		err = config.EscribirAtomico(g.ruta("grupo.json"), b, 0o600)
	}
	if err == nil {
		b, _ = json.Marshal(g.antes)
		if v, e := os.ReadFile(g.ruta("grupo.antes.json")); (e != nil && len(g.antes) > 0) || e == nil && string(v) != string(b) {
			err = config.EscribirAtomico(g.ruta("grupo.antes.json"), b, 0o600)
		}
	}
	if err != nil {
		g.Log("no se pudo guardar el grupo: %v", err)
	}
}

// cambiar modifica el grupo, lo guarda y lo reparte.
func (g *Gestor) cambiar(f func(m *memoria)) {
	g.mu.Lock()
	antes := g.m.Doc.Clonar()
	f(&g.m)
	g.recuperar()
	cambio := !antes.Igual(g.m.Doc)
	g.guardar()
	g.mu.Unlock()
	g.repartir(cambio)
}

// recuperar devuelve el orden y los ajustes de antes si se deshizo la vinculación por
// la que este equipo entró. Con g.mu tomado.
func (g *Gestor) recuperar() {
	for _, u := range g.m.Doc.Uniones {
		if a, ok := g.antes[u.ID]; ok && u.Deshecha {
			g.m.Doc.Recuperar(g.yo, a)
			delete(g.antes, u.ID)
		}
	}
}

// adoptar sustituye el documento por uno que ya incluye el de este equipo, y guarda
// cómo estaba si con eso entra en un grupo. Con g.mu tomado.
func (g *Gestor) adoptar(d *grupo.Doc) {
	for k, u := range d.Uniones {
		if g.m.Doc.Uniones[k] == nil && !u.Deshecha && slices.Contains(u.Entran, g.yo) {
			g.antes[u.ID] = g.m.Doc.Foto()
		}
	}
	mio := g.m.Doc
	g.m.Doc = d.Clonar()
	g.m.Doc.Juntar(mio)
	for _, e := range g.m.Doc.Miembros(g.yo) {
		delete(g.m.Despedidas, e.Clave)
		if e.Clave != g.yo {
			g.m.Estrenado = true
		}
	}
	if len(g.m.Despedidas) == 0 {
		g.m.Ultimo = nil
	}
}

// repartir pone las conexiones de acuerdo con el grupo.
func (g *Gestor) repartir(cambio bool) {
	g.mu.Lock()
	doc := g.m.Doc.Clonar()
	es := map[string]bool{}
	for _, e := range doc.Miembros(g.yo) {
		if e.Clave == g.yo {
			continue
		}
		es[e.Clave] = true
		if g.persigue[e.Clave] == nil {
			ch := make(chan struct{}, 1)
			g.persigue[e.Clave] = ch
			go g.perseguir(e.Clave, ch)
		}
	}
	var fuera, dentro []*control
	for k, c := range g.controles {
		if es[k] {
			dentro = append(dentro, c)
		} else {
			fuera = append(fuera, c)
			delete(g.controles, k)
		}
	}
	rechazos := map[string]*Msj{}
	for _, c := range fuera {
		if r, ok := g.rechazo(c.e.Clave); ok {
			rechazos[c.e.Clave] = g.baja(r)
		}
	}
	var cortar []*canal.Enlace
	for e := range g.abiertos {
		if !es[e.Clave] {
			cortar = append(cortar, e)
		}
	}
	g.mu.Unlock()
	for _, e := range cortar {
		e.Close()
	}
	for _, c := range fuera {
		go func() {
			if m := rechazos[c.e.Clave]; m != nil && c.e.Enviar(m) == nil {
				select { // hablar cierra al llegar el «enterado»
				case <-c.fin:
				case <-time.After(5 * time.Second):
				}
			}
			c.e.Close()
		}()
	}
	if cambio {
		for _, c := range dentro {
			go c.e.Enviar(Msj{T: "grupo", Doc: doc})
		}
	}
	g.escuchar()
	if g.AlCambiar != nil {
		g.AlCambiar()
	}
}

// reconoce dice qué hacer con una clave que llama (R-8 y R-17).
func (g *Gestor) reconoce(clave string) canal.Trato {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m.Doc.Miembro(g.yo, clave) != nil {
		return canal.Miembro
	}
	if _, ok := g.rechazo(clave); ok {
		return canal.DeBaja
	}
	return canal.Desconocida
}

// rechazo dice por qué una clave ya no está. Con g.mu tomado.
func (g *Gestor) rechazo(clave string) (grupo.Rechazo, bool) {
	if _, ok := g.m.Despedidas[clave]; ok {
		return grupo.Rechazo{Motivo: grupo.Salida}, true
	}
	return g.m.Doc.PorQue(g.yo, clave)
}

// escuchar abre el puerto: solo por Tailscale mientras no haya nadie vinculado, y en
// todas las redes cuando lo hay (R-18).
func (g *Gestor) escuchar() {
	g.abriendo.Lock()
	defer g.abriendo.Unlock()
	if g.ctx.Err() != nil {
		return
	}
	g.mu.Lock()
	var dirs []string
	if len(g.m.Doc.Miembros(g.yo)) > 1 {
		dirs = []string{":" + strconv.Itoa(g.puerto)}
	} else {
		for _, ip := range g.cuenta.Yo.IPs {
			dirs = append(dirs, net.JoinHostPort(ip, strconv.Itoa(g.puerto)))
		}
	}
	g.mu.Unlock()
	err := g.servidor.Escuchar(dirs)
	if errors.Is(err, syscall.EADDRINUSE) {
		quien := ""
		if g.Ocupa != nil {
			quien = g.Ocupa(g.puerto)
		}
		if quien == "" {
			quien = "otro programa"
		}
		err = fmt.Errorf("el puerto %d lo ocupa %s", g.puerto, quien)
	}
	g.mu.Lock()
	if err != nil && g.fallo == nil {
		g.Log("no se puede escuchar a otros equipos: %v", err)
	}
	g.fallo = err
	g.mu.Unlock()
}

// Puerto en el que escucha, y por qué no puede, si no puede.
func (g *Gestor) Puerto() (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.puerto, g.fallo
}

func (g *Gestor) CambiarPuerto(p int) {
	g.mu.Lock()
	cambia := p != g.puerto
	g.puerto = p
	g.mu.Unlock()
	if cambia {
		g.mirarRed(true)
		g.escuchar()
	}
}

// Red es la cuenta y la red local que ve este equipo ahora.
func (g *Gestor) Red() (red.Cuenta, red.Local) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cuenta, g.local
}

// mirarRed pone al día las direcciones propias. Dice si cambió la red.
func (g *Gestor) mirarRed(conCuenta bool) bool {
	g.mu.Lock()
	c, puerto := g.cuenta, g.puerto
	g.mu.Unlock()
	if conCuenta {
		c = g.Cuenta(g.ctx)
	}
	l := g.Local(puerto)
	g.mu.Lock()
	cambia := !slices.Equal(l.Direcciones, g.local.Direcciones) || l.Router != g.local.Router || !slices.Equal(c.Yo.IPs, g.cuenta.Yo.IPs)
	if c.Falta != "" && g.cuenta.Yo.ID != "" { // Tailscale parado: sigue siendo el mismo equipo
		c.Yo.ID = g.cuenta.Yo.ID
	}
	g.cuenta, g.local = c, l
	f := g.ficha(c, l)
	if f.Nodo == "" {
		f.Nodo = g.m.Doc.Equipos[g.yo].Ficha.V.Nodo
	}
	mio := g.m.Doc.Equipos[g.yo]
	if len(c.Yo.IPs) == 0 { // Tailscale parado: sus direcciones no cambian, y harán falta al volver
		for _, d := range mio.Ficha.V.Direcciones {
			if ip, _, err := net.SplitHostPort(d); err == nil && red.DeTailscale(d) {
				f.Direcciones = append(f.Direcciones, net.JoinHostPort(ip, strconv.Itoa(puerto)))
			}
		}
	}
	nombre := mio.Nombre.M.N == 0 && c.Yo.Nombre != "" && c.Yo.Nombre != mio.Nombre.V && len(g.m.Doc.Miembros(g.yo)) == 1
	g.mu.Unlock()
	if cambia || nombre {
		g.cambiar(func(m *memoria) {
			if nombre {
				m.Doc.Equipos[g.yo].Nombre.V = c.Yo.Nombre
			}
			m.Doc.Anunciar(g.yo, f)
		})
	}
	return cambia
}

func (g *Gestor) vigilarRed() {
	tic := time.NewTicker(5 * time.Second)
	defer tic.Stop()
	for n := 1; ; n++ {
		select {
		case <-g.ctx.Done():
			g.abriendo.Lock()
			_ = g.servidor.Escuchar(nil)
			g.abriendo.Unlock()
			g.mu.Lock()
			es := slices.Collect(maps.Keys(g.abiertos))
			for _, c := range g.controles {
				es = append(es, c.e)
			}
			g.mu.Unlock()
			for _, e := range es {
				e.Close()
			}
			return
		case <-tic.C:
		}
		c, _ := g.Red()
		_, fallo := g.Puerto()
		if g.mirarRed(n%12 == 0 || c.Falta != "" && n%2 == 0) {
			g.mu.Lock()
			for _, ch := range g.persigue {
				avisar(ch)
			}
			g.mu.Unlock()
		}
		if fallo != nil && n%2 == 0 {
			g.escuchar()
		}
	}
}

func avisar(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Cambios que cualquiera puede hacer en el grupo.

func (g *Gestor) Ordenar(claves []string, modo string) {
	g.cambiar(func(m *memoria) {
		if claves != nil {
			m.Doc.Ordenar(g.yo, claves)
		}
		if modo != "" {
			m.Doc.PonerModo(g.yo, modo)
		}
	})
}

func (g *Gestor) Pausar(si bool) { g.cambiar(func(m *memoria) { m.Doc.Pausar(g.yo, si) }) }

func (g *Gestor) Usar(clave string, si bool) {
	g.cambiar(func(m *memoria) { m.Doc.Usar(g.yo, clave, si) })
}

func (g *Gestor) Ajustar(ajustes map[string]string) {
	g.cambiar(func(m *memoria) {
		for k, v := range ajustes {
			if m.Doc.Ajustes[k].V != v {
				m.Doc.Ajustar(g.yo, k, v)
			}
		}
	})
}

func (g *Gestor) Colorear(proyecto string) {
	g.mu.Lock()
	_, cambia := g.m.Doc.Clonar().Colorear(g.yo, proyecto, time.Now().UnixMilli())
	g.mu.Unlock()
	if cambia {
		g.cambiar(func(m *memoria) { m.Doc.Colorear(g.yo, proyecto, time.Now().UnixMilli()) })
	}
}

// ConfirmarLimpieza deja que se borre lo que sobra con menos días. Solo lo pide una
// persona, y vale para todos los equipos del grupo de ahora.
func (g *Gestor) ConfirmarLimpieza(vistos map[string]string) {
	g.cambiar(func(m *memoria) { m.Doc.Confirmar(g.yo, vistos) })
}

func (g *Gestor) Confirmada(ajuste string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.m.Doc.Confirmada(g.yo, ajuste)
}

// Renombrar cambia el nombre de un equipo del grupo (R-14).
func (g *Gestor) Renombrar(clave, nombre string) error {
	nombre = strings.TrimSpace(nombre)
	if n := len([]rune(nombre)); n == 0 || n > 40 || strings.ContainsFunc(nombre, func(r rune) bool { return r < ' ' }) {
		return errors.New("el nombre debe tener entre 1 y 40 letras")
	}
	bien := false
	g.cambiar(func(m *memoria) { bien = m.Doc.Renombrar(g.yo, clave, nombre) })
	if !bien {
		return fmt.Errorf("ya hay otro equipo que se llama %q", nombre)
	}
	return nil
}

// Quitar desvincula un equipo de todos. Si es este mismo, sale del grupo (R-16).
func (g *Gestor) Quitar(clave string, borrar bool) {
	if clave != g.yo {
		g.Log("se desvincula %s", clave)
		g.cambiar(func(m *memoria) { m.Doc.Quitar(clave, grupo.Desvinculado, borrar) })
		return
	}
	g.Log("este equipo sale del grupo")
	g.cambiar(func(m *memoria) {
		if m.Despedidas == nil {
			m.Despedidas = map[string][]string{}
		}
		for _, e := range m.Doc.Miembros(g.yo) {
			if e.Clave != g.yo {
				m.Despedidas[e.Clave] = e.Ficha.V.Direcciones
			}
		}
		// Se despide con lo que sabe: puede que presentara a dos que aún no se conocen.
		m.Ultimo = m.Doc.Clonar()
		g.quedarSolo(m, 0)
	})
	if g.AlSalir != nil {
		g.AlSalir()
	}
}

// quedarSolo vacía la lista. baja es el contador con el que lo dieron de baja.
func (g *Gestor) quedarSolo(m *memoria, baja int64) {
	m.Doc = m.Doc.Vaciar(g.yo)
	e := m.Doc.Equipos[g.yo]
	e.Baja = max(e.Alta, baja)
	g.antes = map[string]grupo.Antes{}
}

// quitado: el equipo de esta clave dice que se ha desvinculado a este.
func (g *Gestor) quitado(clave string, r grupo.Rechazo) {
	aplicado := false
	g.cambiar(func(m *memoria) {
		if m.Doc.Miembro(g.yo, clave) == nil || r.Baja < m.Doc.Equipos[g.yo].Alta {
			return // ya lo sabía, o es una baja de antes de volver a vincularse
		}
		aplicado = true
		g.quedarSolo(m, r.Baja)
		m.Avisos = append(m.Avisos, Aviso{ID: azar(6), Tipo: AvisoDesvinculado, Cuando: time.Now().UnixMilli()})
	})
	if !aplicado {
		return
	}
	g.Log("este equipo ha sido desvinculado (borrar copias: %v)", r.Borrar)
	if g.AlSalir != nil {
		g.AlSalir()
	}
	if r.Borrar && g.Borrar != nil {
		g.Borrar()
	}
}

// NoHeSidoYo deshace una vinculación entera y no acepta más hasta que se vincule
// desde aquí (R-10).
func (g *Gestor) NoHeSidoYo(union string) {
	g.Log("se deshace la vinculación %s", union)
	g.cambiar(func(m *memoria) {
		m.Doc.Deshacer(union)
		m.Cerrado = true
	})
}

// Avisos que esperan a una persona, los más nuevos primero.
func (g *Gestor) Avisos() []Aviso {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := slices.Clone(g.m.Avisos)
	nombres := g.m.Doc.Nombres(g.yo)
	for _, u := range g.m.Doc.Uniones {
		if u.Copia > 0 || u.Deshecha || !slices.Contains(u.Lado, g.yo) || slices.Contains(g.m.Vistos, u.ID) || len(nombres) < 2 {
			continue
		}
		// Quien los unió pudo salir después: el aviso sigue hasta que alguien lo cierre.
		quien := nombres[u.De]
		if e := g.m.Doc.Equipos[u.De]; quien == "" && e != nil {
			quien = e.Nombre.V
		}
		r = append(r, Aviso{ID: u.ID, Tipo: AvisoVinculado, Equipo: u.De, Quien: quien, Union: u.ID, Cuando: u.Cuando})
	}
	for id, s := range g.pedidas {
		r = append(r, Aviso{ID: id, Tipo: AvisoSolicitud, Equipo: s.Clave, Quien: s.Nombre, Cuando: s.desde.UnixMilli()})
	}
	slices.SortFunc(r, func(a, b Aviso) int { return int(b.Cuando - a.Cuando) })
	return r
}

func (g *Gestor) CerrarAviso(id string) {
	g.cambiar(func(m *memoria) {
		m.Avisos = slices.DeleteFunc(m.Avisos, func(a Aviso) bool { return a.ID == id })
		if m.Doc.Uniones[id+"/0"] != nil && !slices.Contains(m.Vistos, id) {
			m.Vistos = append(m.Vistos, id)
		}
	})
}

// Responder contesta a un equipo que pide vincularse con este (R-26).
func (g *Gestor) Responder(id string, si bool) bool {
	g.mu.Lock()
	s := g.pedidas[id]
	delete(g.pedidas, id)
	g.mu.Unlock()
	if s == nil {
		return false
	}
	s.respuesta <- si
	return true
}

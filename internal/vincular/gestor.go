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
const Protocol = 1

const (
	esperaAceptar = 5 * time.Minute  // R-26
	probarWifi    = 30 * time.Second // R-21
	reintento     = 8 * time.Second
)

// Gestor lleva el grupo de este equipo.
type Manager struct {
	Dir     string // ~/.trun
	Version string
	Factory group.Factory
	Log     func(string, ...any)

	// Lo que cuenta de este equipo en cada latido, y qué hacer con lo de los demás.
	State       func() any
	OnHeartbeat func(key string, estado json.RawMessage)
	OnMessage   func(key, tipo string, cuerpo json.RawMessage)
	OnChange    func()                    // cambió el grupo: equipos, orden o ajustes
	OnDrop      func(key string)          // se perdió la conexión con un equipo
	Serve       func(*canal.Conn, Header) // abre un trabajo o una copia
	Delete      func()                    // borrar las copias de código de los demás
	OnLeave     func()                    // este equipo ya no es de su grupo
	Install     http.Handler              // la línea de R-1

	// En las pruebas se cambian: lo normal es preguntar a Tailscale y al sistema.
	Account  func(context.Context) red.Account
	Who      func(context.Context, string) (red.PeerNode, error)
	Local    func(puerto int) red.Local
	Name     string                  // si Tailscale no da otro
	Taking   func(puerto int) string // qué programa tiene cogido el puerto
	Deadline time.Duration           // para aceptar una vinculación

	id       *canal.Identity
	servidor *canal.Server
	yo       string
	ctx      context.Context

	mu        sync.Mutex
	m         memoria
	before    map[string]group.Before // por vinculación (R-10)
	puerto    int
	fallo     error // el puerto no se pudo abrir
	cuenta    red.Account
	local     red.Local
	controles map[string]*control
	persigue  map[string]chan struct{} // un aviso para volver a probar ya
	esperan   map[string]chan *canal.Conn
	pedidas   map[string]*LinkRequest
	uno       chan struct{}        // una vinculación a la vez
	abiertos  map[*canal.Conn]bool // trabajos y copias: se cortan si el otro deja el grupo
	ajenos    map[string]bool      // están en el grupo, pero ellos aún no conocen a este

	abriendo sync.Mutex // de una en una: abrir el puerto
}

// memoria es grupo.json: el documento del grupo y lo que es solo de este equipo.
type memoria struct {
	Doc       *group.Doc          `json:"doc"`
	Installer string              `json:"instalador,omitempty"` // el equipo que lo instaló (R-26)
	Tried     bool                `json:"estrenado,omitempty"`  // ya se ha vinculado alguna vez
	Closed    bool                `json:"cerrado,omitempty"`    // «No he sido yo»: no acepta hasta vincular desde aquí
	SeenOnes  []string            `json:"vistos,omitempty"`     // avisos que alguien cerró
	Farewells map[string][]string `json:"despedidas,omitempty"` // a quién falta decirle que este salió
	Notices   []Notice            `json:"avisos,omitempty"`
	Last      *group.Doc          `json:"ultimo,omitempty"` // el grupo del que salió, para la despedida
}

// Aviso que se queda hasta que una persona lo cierra.
type Notice struct {
	ID    string `json:"id"`
	Kind  string `json:"tipo"` // vinculado, solicitud, desvinculado
	Peer  string `json:"equipo,omitempty"`
	Who   string `json:"quien,omitempty"`
	Union string `json:"union,omitempty"`
	When  int64  `json:"cuando"`
}

const (
	NoticeLinked   = "vinculado"
	NoticeRequest  = "solicitud"
	NoticeUnlinked = "desvinculado"
)

// Solicitud es otro equipo de la cuenta que pide vincularse con este.
type LinkRequest struct {
	Key, Name string
	desde     time.Time
	respuesta chan bool
}

func azar(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (g *Manager) ruta(n string) string { return filepath.Join(g.Dir, n) }

// Preparar lee la clave y el grupo, sin tocar la red. ajustes son los comunes de
// config.toml: si alguno cambió con trun parado, vale como un cambio hecho ahora.
func (g *Manager) Prepare(ctx context.Context, puerto int, ajustes, before map[string]string) error {
	if g.Account == nil {
		g.Account = red.MyAccount
	}
	if g.Who == nil {
		g.Who = red.Who
	}
	if g.Local == nil {
		g.Local = red.HereLocal
	}
	if g.Deadline == 0 {
		g.Deadline = esperaAceptar
	}
	id, err := canal.Identify(g.ruta("clave"))
	if err != nil {
		return err
	}
	g.id, g.yo, g.ctx, g.puerto = id, id.Key, ctx, puerto
	g.controles, g.persigue = map[string]*control{}, map[string]chan struct{}{}
	g.esperan, g.pedidas, g.uno = map[string]chan *canal.Conn{}, map[string]*LinkRequest{}, make(chan struct{}, 1)
	g.before, g.abiertos, g.ajenos = map[string]group.Before{}, map[*canal.Conn]bool{}, map[string]bool{}
	if b, err := os.ReadFile(g.ruta("grupo.antes.json")); err == nil {
		_ = json.Unmarshal(b, &g.before)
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
		g.m.Doc = g.m.Doc.Clone()
	case err != nil && !errors.Is(err, os.ErrNotExist):
		// Lo que no se entiende no se pisa sin más: se aparta para poder mirarlo.
		g.Log("grupo.json no se puede leer (%v): se aparta y este equipo empieza solo", err)
		_ = os.Rename(g.ruta("grupo.json"), g.ruta("grupo.roto.json"))
		g.m = memoria{}
	}
	if g.m.Doc == nil || g.m.Doc.Peers[g.yo] == nil {
		g.m.Doc = group.New(g.yo, g.Name, g.ficha(red.Account{}, red.Local{}))
		g.m.Doc.Peers[g.yo].Born = time.Now().UnixMilli()
	}
	for k, v := range ajustes {
		if a, ok := g.m.Doc.Settings[k]; !ok {
			g.m.Doc.Settings[k] = group.Datum[string]{V: v}
		} else if a.V != v && before[k] != v {
			g.m.Doc.Adjust(g.yo, k, v)
		}
	}
	if b, err := os.ReadFile(g.ruta("instalador")); err == nil {
		g.m.Installer = strings.TrimSpace(string(b))
	}
	g.servidor = &canal.Server{ID: id, Recognizes: g.reconoce, Who: g.Who, Serve: g.llega, Install: g.Install}
	g.mu.Lock()
	g.guardar()
	g.mu.Unlock()
	return nil
}

// Arrancar abre el puerto y busca a los demás. Sigue hasta que termina el ctx de
// Preparar.
func (g *Manager) Start() {
	g.mirarRed(true)
	g.repartir(false)
	go g.vigilarRed()
	go g.despedirse()
}

func (g *Manager) ficha(c red.Account, l red.Local) group.Card {
	f := group.Card{System: red.System(), Arq: runtime.GOARCH, Cores: config.Logical(), PeerNode: c.Yo.ID, Addresses: slices.Clone(l.Addresses)}
	for _, ip := range c.Yo.IPs {
		if strings.Contains(ip, ".") {
			f.Addresses = append(f.Addresses, net.JoinHostPort(ip, strconv.Itoa(g.puerto)))
		}
	}
	return f
}

// Yo es la clave de este equipo.
func (g *Manager) Yo() string { return g.yo }

// Doc es una copia de lo que sabe este equipo del grupo.
func (g *Manager) Doc() *group.Doc {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.m.Doc.Clone()
}

// guardar escribe grupo.json. Con g.mu tomado.
func (g *Manager) guardar() {
	b, err := json.MarshalIndent(g.m, "", " ")
	if err == nil {
		err = config.WriteAtomic(g.ruta("grupo.json"), b, 0o600)
	}
	if err == nil {
		b, _ = json.Marshal(g.before)
		if v, e := os.ReadFile(g.ruta("grupo.antes.json")); (e != nil && len(g.before) > 0) || e == nil && string(v) != string(b) {
			err = config.WriteAtomic(g.ruta("grupo.antes.json"), b, 0o600)
		}
	}
	if err != nil {
		g.Log("no se pudo guardar el grupo: %v", err)
	}
}

// cambiar modifica el grupo, lo guarda y lo reparte.
func (g *Manager) cambiar(f func(m *memoria)) {
	g.mu.Lock()
	before := g.m.Doc.Clone()
	f(&g.m)
	g.recuperar()
	cambio := !before.Same(g.m.Doc)
	g.guardar()
	g.mu.Unlock()
	g.repartir(cambio)
}

// recuperar devuelve el orden y los ajustes de antes si se deshizo la vinculación por
// la que este equipo entró. Con g.mu tomado.
func (g *Manager) recuperar() {
	for _, u := range g.m.Doc.Unions {
		if a, ok := g.before[u.ID]; ok && u.Undone {
			g.m.Doc.Recover(g.yo, a)
			delete(g.before, u.ID)
		}
	}
}

// adoptar sustituye el documento por uno que ya incluye el de este equipo, y guarda
// cómo estaba si con eso entra en un grupo. Con g.mu tomado.
func (g *Manager) adoptar(d *group.Doc) {
	for k, u := range d.Unions {
		if g.m.Doc.Unions[k] == nil && !u.Undone && slices.Contains(u.Joining, g.yo) {
			g.before[u.ID] = g.m.Doc.Snapshot()
		}
	}
	mio := g.m.Doc
	g.m.Doc = d.Clone()
	g.m.Doc.Merge(mio)
	for _, e := range g.m.Doc.Members(g.yo) {
		delete(g.m.Farewells, e.Key)
		if e.Key != g.yo {
			g.m.Tried = true
		}
	}
	if len(g.m.Farewells) == 0 {
		g.m.Last = nil
	}
}

// repartir pone las conexiones de acuerdo con el grupo.
func (g *Manager) repartir(cambio bool) {
	g.mu.Lock()
	doc := g.m.Doc.Clone()
	es := map[string]bool{}
	for _, e := range doc.Members(g.yo) {
		if e.Key == g.yo {
			continue
		}
		es[e.Key] = true
		if g.persigue[e.Key] == nil {
			ch := make(chan struct{}, 1)
			g.persigue[e.Key] = ch
			go g.perseguir(e.Key, ch)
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
	refusals := map[string]*Msj{}
	for _, c := range fuera {
		if r, ok := g.refusal(c.e.Key); ok {
			refusals[c.e.Key] = g.baja(r)
		}
	}
	var cortar []*canal.Conn
	for e := range g.abiertos {
		if !es[e.Key] {
			cortar = append(cortar, e)
		}
	}
	g.mu.Unlock()
	for _, e := range cortar {
		e.Close()
	}
	for _, c := range fuera {
		go func() {
			if m := refusals[c.e.Key]; m != nil && c.e.Send(m) == nil {
				select { // hablar cierra al llegar el «enterado»
				case <-c.end:
				case <-time.After(5 * time.Second):
				}
			}
			c.e.Close()
		}()
	}
	if cambio {
		for _, c := range dentro {
			go c.e.Send(Msj{T: "grupo", Doc: doc})
		}
	}
	g.escuchar()
	if g.OnChange != nil {
		g.OnChange()
	}
}

// reconoce dice qué hacer con una clave que llama (R-8 y R-17).
func (g *Manager) reconoce(key string) canal.Treatment {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m.Doc.Member(g.yo, key) != nil {
		return canal.Member
	}
	if _, ok := g.refusal(key); ok {
		return canal.OfRemoval
	}
	return canal.Unknown
}

// rechazo dice por qué una clave ya no está. Con g.mu tomado.
func (g *Manager) refusal(key string) (group.Rejection, bool) {
	if _, ok := g.m.Farewells[key]; ok {
		return group.Rejection{Reason: group.Output}, true
	}
	return g.m.Doc.Why(g.yo, key)
}

// escuchar abre el puerto: solo por Tailscale mientras no haya nadie vinculado, y en
// todas las redes cuando lo hay (R-18).
func (g *Manager) escuchar() {
	g.abriendo.Lock()
	defer g.abriendo.Unlock()
	if g.ctx.Err() != nil {
		return
	}
	g.mu.Lock()
	var dirs []string
	if len(g.m.Doc.Members(g.yo)) > 1 {
		dirs = []string{":" + strconv.Itoa(g.puerto)}
	} else {
		for _, ip := range g.cuenta.Yo.IPs {
			dirs = append(dirs, net.JoinHostPort(ip, strconv.Itoa(g.puerto)))
		}
	}
	g.mu.Unlock()
	err := g.servidor.Listen(dirs)
	if errors.Is(err, syscall.EADDRINUSE) {
		quien := ""
		if g.Taking != nil {
			quien = g.Taking(g.puerto)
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
func (g *Manager) Port() (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.puerto, g.fallo
}

func (g *Manager) ChangePort(p int) {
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
func (g *Manager) Network() (red.Account, red.Local) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cuenta, g.local
}

// mirarRed pone al día las direcciones propias. Dice si cambió la red.
func (g *Manager) mirarRed(conCuenta bool) bool {
	g.mu.Lock()
	c, puerto := g.cuenta, g.puerto
	g.mu.Unlock()
	if conCuenta {
		c = g.Account(g.ctx)
	}
	l := g.Local(puerto)
	g.mu.Lock()
	cambia := !slices.Equal(l.Addresses, g.local.Addresses) || l.Router != g.local.Router || !slices.Equal(c.Yo.IPs, g.cuenta.Yo.IPs)
	if c.Missing != "" && g.cuenta.Yo.ID != "" { // Tailscale parado: sigue siendo el mismo equipo
		c.Yo.ID = g.cuenta.Yo.ID
	}
	g.cuenta, g.local = c, l
	f := g.ficha(c, l)
	if f.PeerNode == "" {
		f.PeerNode = g.m.Doc.Peers[g.yo].Card.V.PeerNode
	}
	mio := g.m.Doc.Peers[g.yo]
	if len(c.Yo.IPs) == 0 { // Tailscale parado: sus direcciones no cambian, y harán falta al volver
		for _, d := range mio.Card.V.Addresses {
			if ip, _, err := net.SplitHostPort(d); err == nil && red.OfTailscale(d) {
				f.Addresses = append(f.Addresses, net.JoinHostPort(ip, strconv.Itoa(puerto)))
			}
		}
	}
	nombre := mio.Name.M.N == 0 && c.Yo.Name != "" && c.Yo.Name != mio.Name.V && len(g.m.Doc.Members(g.yo)) == 1
	g.mu.Unlock()
	if cambia || nombre {
		g.cambiar(func(m *memoria) {
			if nombre {
				m.Doc.Peers[g.yo].Name.V = c.Yo.Name
			}
			m.Doc.Announce(g.yo, f)
		})
	}
	return cambia
}

func (g *Manager) vigilarRed() {
	tic := time.NewTicker(5 * time.Second)
	defer tic.Stop()
	for n := 1; ; n++ {
		select {
		case <-g.ctx.Done():
			g.abriendo.Lock()
			_ = g.servidor.Listen(nil)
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
		c, _ := g.Network()
		_, fallo := g.Port()
		if g.mirarRed(n%12 == 0 || c.Missing != "" && n%2 == 0) {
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

func (g *Manager) Sort(claves []string, modo string) {
	g.cambiar(func(m *memoria) {
		if claves != nil {
			m.Doc.Sort(g.yo, claves)
		}
		if modo != "" {
			m.Doc.SetMode(g.yo, modo)
		}
	})
}

func (g *Manager) PauseAll(si bool) { g.cambiar(func(m *memoria) { m.Doc.PauseAll(g.yo, si) }) }

func (g *Manager) Use(key string, si bool) {
	g.cambiar(func(m *memoria) { m.Doc.Use(g.yo, key, si) })
}

func (g *Manager) Adjust(ajustes map[string]string) {
	g.cambiar(func(m *memoria) {
		for k, v := range ajustes {
			if m.Doc.Settings[k].V != v {
				m.Doc.Adjust(g.yo, k, v)
			}
		}
	})
}

func (g *Manager) Colour(project string) {
	g.mu.Lock()
	_, cambia := g.m.Doc.Clone().Colour(g.yo, project, time.Now().UnixMilli())
	g.mu.Unlock()
	if cambia {
		g.cambiar(func(m *memoria) { m.Doc.Colour(g.yo, project, time.Now().UnixMilli()) })
	}
}

// ConfirmarLimpieza deja que se borre lo que sobra con menos días. Solo lo pide una
// persona, y vale para todos los equipos del grupo de ahora.
func (g *Manager) ConfirmCleanup(vistos map[string]string) {
	g.cambiar(func(m *memoria) { m.Doc.Confirm(g.yo, vistos) })
}

func (g *Manager) Confirmed(ajuste string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.m.Doc.Confirmed(g.yo, ajuste)
}

// Renombrar cambia el nombre de un equipo del grupo (R-14).
func (g *Manager) Rename(key, nombre string) error {
	nombre = strings.TrimSpace(nombre)
	if n := len([]rune(nombre)); n == 0 || n > 40 || strings.ContainsFunc(nombre, func(r rune) bool { return r < ' ' }) {
		return errors.New("el nombre debe tener entre 1 y 40 letras")
	}
	bien := false
	g.cambiar(func(m *memoria) { bien = m.Doc.Rename(g.yo, key, nombre) })
	if !bien {
		return fmt.Errorf("ya hay otro equipo que se llama %q", nombre)
	}
	return nil
}

// Quitar desvincula un equipo de todos. Si es este mismo, sale del grupo (R-16).
func (g *Manager) Remove(key string, borrar bool) {
	if key != g.yo {
		g.Log("se desvincula %s", key)
		g.cambiar(func(m *memoria) { m.Doc.Remove(key, group.Unlinked, borrar) })
		return
	}
	g.Log("este equipo sale del grupo")
	g.cambiar(func(m *memoria) {
		if m.Farewells == nil {
			m.Farewells = map[string][]string{}
		}
		for _, e := range m.Doc.Members(g.yo) {
			if e.Key != g.yo {
				m.Farewells[e.Key] = e.Card.V.Addresses
			}
		}
		// Se despide con lo que sabe: puede que presentara a dos que aún no se conocen.
		m.Last = m.Doc.Clone()
		g.quedarSolo(m, 0)
	})
	if g.OnLeave != nil {
		g.OnLeave()
	}
}

// quedarSolo vacía la lista. baja es el contador con el que lo dieron de baja.
func (g *Manager) quedarSolo(m *memoria, baja int64) {
	m.Doc = m.Doc.Drain(g.yo)
	e := m.Doc.Peers[g.yo]
	e.Removal = max(e.Joined, baja)
	g.before = map[string]group.Before{}
}

// quitado: el equipo de esta clave dice que se ha desvinculado a este.
func (g *Manager) quitado(key string, r group.Rejection) {
	aplicado := false
	g.cambiar(func(m *memoria) {
		if m.Doc.Member(g.yo, key) == nil || r.Removal < m.Doc.Peers[g.yo].Joined {
			return // ya lo sabía, o es una baja de antes de volver a vincularse
		}
		aplicado = true
		g.quedarSolo(m, r.Removal)
		m.Notices = append(m.Notices, Notice{ID: azar(6), Kind: NoticeUnlinked, When: time.Now().UnixMilli()})
	})
	if !aplicado {
		return
	}
	g.Log("este equipo ha sido desvinculado (borrar copias: %v)", r.Delete)
	if g.OnLeave != nil {
		g.OnLeave()
	}
	if r.Delete && g.Delete != nil {
		g.Delete()
	}
}

// NoHeSidoYo deshace una vinculación entera y no acepta más hasta que se vincule
// desde aquí (R-10).
func (g *Manager) WasNotMe(union string) {
	g.Log("se deshace la vinculación %s", union)
	g.cambiar(func(m *memoria) {
		m.Doc.Undo(union)
		m.Closed = true
	})
}

// Avisos que esperan a una persona, los más nuevos primero.
func (g *Manager) Notices() []Notice {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := slices.Clone(g.m.Notices)
	nombres := g.m.Doc.Names(g.yo)
	for _, u := range g.m.Doc.Unions {
		if u.Copy > 0 || u.Undone || !slices.Contains(u.Side, g.yo) || slices.Contains(g.m.SeenOnes, u.ID) || len(nombres) < 2 {
			continue
		}
		// Quien los unió pudo salir después: el aviso sigue hasta que alguien lo cierre.
		quien := nombres[u.De]
		if e := g.m.Doc.Peers[u.De]; quien == "" && e != nil {
			quien = e.Name.V
		}
		r = append(r, Notice{ID: u.ID, Kind: NoticeLinked, Peer: u.De, Who: quien, Union: u.ID, When: u.When})
	}
	for id, s := range g.pedidas {
		r = append(r, Notice{ID: id, Kind: NoticeRequest, Peer: s.Key, Who: s.Name, When: s.desde.UnixMilli()})
	}
	slices.SortFunc(r, func(a, b Notice) int { return int(b.When - a.When) })
	return r
}

func (g *Manager) DismissNotice(id string) {
	g.cambiar(func(m *memoria) {
		m.Notices = slices.DeleteFunc(m.Notices, func(a Notice) bool { return a.ID == id })
		if m.Doc.Unions[id+"/0"] != nil && !slices.Contains(m.SeenOnes, id) {
			m.SeenOnes = append(m.SeenOnes, id)
		}
	})
}

// Responder contesta a un equipo que pide vincularse con este (R-26).
func (g *Manager) Answer(id string, si bool) bool {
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

// Package vincular une y separa tus equipos y mantiene la conexión entre ellos
// (0002, R-4 a R-24). No sabe de terminal ni de HTTP: lo usan la consola y el panel.
package link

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
	waitAccept = 5 * time.Minute  // R-26
	tryWifi    = 30 * time.Second // R-21
	retryAt    = 8 * time.Second
)

// Gestor lleva el grupo de este equipo.
type Manager struct {
	Dir     string // ~/.trun
	Version string
	Factory group.Factory
	Log     func(string, ...any)

	// Lo que cuenta de este equipo en cada latido, y qué hacer con lo de los demás.
	State       func() any
	OnHeartbeat func(key string, state json.RawMessage)
	OnMessage   func(key, kind string, body json.RawMessage)
	OnChange    func()                      // cambió el grupo: equipos, orden o ajustes
	OnDrop      func(key string)            // se perdió la conexión con un equipo
	Serve       func(*channel.Conn, Header) // abre un trabajo o una copia
	Delete      func()                      // borrar las copias de código de los demás
	OnLeave     func()                      // este equipo ya no es de su grupo
	Install     http.Handler                // la línea de R-1

	// En las pruebas se cambian: lo normal es preguntar a Tailscale y al sistema.
	Account  func(context.Context) network.Account
	Who      func(context.Context, string) (network.PeerNode, error)
	Local    func(port int) network.Local
	Name     string                // si Tailscale no da otro
	Taking   func(port int) string // qué programa tiene cogido el puerto
	Deadline time.Duration         // para aceptar una vinculación

	id     *channel.Identity
	server *channel.Server
	yo     string
	ctx    context.Context

	mu         sync.Mutex
	m          memory
	before     map[string]group.Before // por vinculación (R-10)
	port       int
	failure    error // el puerto no se pudo abrir
	account    network.Account
	local      network.Local
	controls   map[string]*control
	chases     map[string]chan struct{} // un aviso para volver a probar ya
	areWaiting map[string]chan *channel.Conn
	askedOnes  map[string]*LinkRequest
	one        chan struct{}          // una vinculación a la vez
	openedOnes map[*channel.Conn]bool // trabajos y copias: se cortan si el otro deja el grupo
	guests     map[string]bool        // están en el grupo, pero ellos aún no conocen a este

	opening sync.Mutex // de una en una: abrir el puerto
}

// memoria es grupo.json: el documento del grupo y lo que es solo de este equipo.
type memory struct {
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
	since     time.Time
	response  chan bool
}

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (g *Manager) path(n string) string { return filepath.Join(g.Dir, n) }

// Preparar lee la clave y el grupo, sin tocar la red. ajustes son los comunes de
// config.toml: si alguno cambió con trun parado, vale como un cambio hecho ahora.
func (g *Manager) Prepare(ctx context.Context, port int, settings, before map[string]string) error {
	if g.Account == nil {
		g.Account = network.MyAccount
	}
	if g.Who == nil {
		g.Who = network.Who
	}
	if g.Local == nil {
		g.Local = network.HereLocal
	}
	if g.Deadline == 0 {
		g.Deadline = waitAccept
	}
	id, err := channel.Identify(g.path("clave"))
	if err != nil {
		return err
	}
	g.id, g.yo, g.ctx, g.port = id, id.Key, ctx, port
	g.controls, g.chases = map[string]*control{}, map[string]chan struct{}{}
	g.areWaiting, g.askedOnes, g.one = map[string]chan *channel.Conn{}, map[string]*LinkRequest{}, make(chan struct{}, 1)
	g.before, g.openedOnes, g.guests = map[string]group.Before{}, map[*channel.Conn]bool{}, map[string]bool{}
	if b, err := os.ReadFile(g.path("grupo.antes.json")); err == nil {
		_ = json.Unmarshal(b, &g.before)
	}
	b, err := os.ReadFile(g.path("grupo.json"))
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
		_ = os.Rename(g.path("grupo.json"), g.path("grupo.roto.json"))
		g.m = memory{}
	}
	if g.m.Doc == nil || g.m.Doc.Peers[g.yo] == nil {
		g.m.Doc = group.New(g.yo, g.Name, g.card(network.Account{}, network.Local{}))
		g.m.Doc.Peers[g.yo].Born = time.Now().UnixMilli()
	}
	for k, v := range settings {
		if a, ok := g.m.Doc.Settings[k]; !ok {
			g.m.Doc.Settings[k] = group.Datum[string]{V: v}
		} else if a.V != v && before[k] != v {
			g.m.Doc.Adjust(g.yo, k, v)
		}
	}
	if b, err := os.ReadFile(g.path("instalador")); err == nil {
		g.m.Installer = strings.TrimSpace(string(b))
	}
	g.server = &channel.Server{ID: id, Recognizes: g.recognizes, Who: g.Who, Serve: g.arrives, Install: g.Install}
	g.mu.Lock()
	g.save()
	g.mu.Unlock()
	return nil
}

// Arrancar abre el puerto y busca a los demás. Sigue hasta que termina el ctx de
// Preparar.
func (g *Manager) Start() {
	g.lookNetwork(true)
	g.share(false)
	go g.watchNetwork()
	go g.sayGoodbye()
}

func (g *Manager) card(c network.Account, l network.Local) group.Card {
	f := group.Card{System: network.System(), Arq: runtime.GOARCH, Cores: config.Logical(), PeerNode: c.Yo.ID, Addresses: slices.Clone(l.Addresses)}
	for _, ip := range c.Yo.IPs {
		if strings.Contains(ip, ".") {
			f.Addresses = append(f.Addresses, net.JoinHostPort(ip, strconv.Itoa(g.port)))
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
func (g *Manager) save() {
	b, err := json.MarshalIndent(g.m, "", " ")
	if err == nil {
		err = config.WriteAtomic(g.path("grupo.json"), b, 0o600)
	}
	if err == nil {
		b, _ = json.Marshal(g.before)
		if v, e := os.ReadFile(g.path("grupo.antes.json")); (e != nil && len(g.before) > 0) || e == nil && string(v) != string(b) {
			err = config.WriteAtomic(g.path("grupo.antes.json"), b, 0o600)
		}
	}
	if err != nil {
		g.Log("no se pudo guardar el grupo: %v", err)
	}
}

// cambiar modifica el grupo, lo guarda y lo reparte.
func (g *Manager) replace(f func(m *memory)) {
	g.mu.Lock()
	before := g.m.Doc.Clone()
	f(&g.m)
	g.recover()
	changedCh := !before.Same(g.m.Doc)
	g.save()
	g.mu.Unlock()
	g.share(changedCh)
}

// recuperar devuelve el orden y los ajustes de antes si se deshizo la vinculación por
// la que este equipo entró. Con g.mu tomado.
func (g *Manager) recover() {
	for _, u := range g.m.Doc.Unions {
		if a, ok := g.before[u.ID]; ok && u.Undone {
			g.m.Doc.Recover(g.yo, a)
			delete(g.before, u.ID)
		}
	}
}

// adoptar sustituye el documento por uno que ya incluye el de este equipo, y guarda
// cómo estaba si con eso entra en un grupo. Con g.mu tomado.
func (g *Manager) adopt(d *group.Doc) {
	for k, u := range d.Unions {
		if g.m.Doc.Unions[k] == nil && !u.Undone && slices.Contains(u.Joining, g.yo) {
			g.before[u.ID] = g.m.Doc.Snapshot()
		}
	}
	myOne := g.m.Doc
	g.m.Doc = d.Clone()
	g.m.Doc.Merge(myOne)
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
func (g *Manager) share(changedCh bool) {
	g.mu.Lock()
	doc := g.m.Doc.Clone()
	es := map[string]bool{}
	for _, e := range doc.Members(g.yo) {
		if e.Key == g.yo {
			continue
		}
		es[e.Key] = true
		if g.chases[e.Key] == nil {
			ch := make(chan struct{}, 1)
			g.chases[e.Key] = ch
			go g.chase(e.Key, ch)
		}
	}
	var away, inside []*control
	for k, c := range g.controls {
		if es[k] {
			inside = append(inside, c)
		} else {
			away = append(away, c)
			delete(g.controls, k)
		}
	}
	refusals := map[string]*Msj{}
	for _, c := range away {
		if r, ok := g.refusal(c.e.Key); ok {
			refusals[c.e.Key] = g.removal(r)
		}
	}
	var cut []*channel.Conn
	for e := range g.openedOnes {
		if !es[e.Key] {
			cut = append(cut, e)
		}
	}
	g.mu.Unlock()
	for _, e := range cut {
		e.Close()
	}
	for _, c := range away {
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
	if changedCh {
		for _, c := range inside {
			go c.e.Send(Msj{T: "grupo", Doc: doc})
		}
	}
	g.listen()
	if g.OnChange != nil {
		g.OnChange()
	}
}

// reconoce dice qué hacer con una clave que llama (R-8 y R-17).
func (g *Manager) recognizes(key string) channel.Treatment {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m.Doc.Member(g.yo, key) != nil {
		return channel.Member
	}
	if _, ok := g.refusal(key); ok {
		return channel.OfRemoval
	}
	return channel.Unknown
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
func (g *Manager) listen() {
	g.opening.Lock()
	defer g.opening.Unlock()
	if g.ctx.Err() != nil {
		return
	}
	g.mu.Lock()
	var dirs []string
	if len(g.m.Doc.Members(g.yo)) > 1 {
		dirs = []string{":" + strconv.Itoa(g.port)}
	} else {
		for _, ip := range g.account.Yo.IPs {
			dirs = append(dirs, net.JoinHostPort(ip, strconv.Itoa(g.port)))
		}
	}
	g.mu.Unlock()
	err := g.server.Listen(dirs)
	if errors.Is(err, syscall.EADDRINUSE) {
		who := ""
		if g.Taking != nil {
			who = g.Taking(g.port)
		}
		if who == "" {
			who = "otro programa"
		}
		err = fmt.Errorf("el puerto %d lo ocupa %s", g.port, who)
	}
	g.mu.Lock()
	if err != nil && g.failure == nil {
		g.Log("no se puede escuchar a otros equipos: %v", err)
	}
	g.failure = err
	g.mu.Unlock()
}

// Puerto en el que escucha, y por qué no puede, si no puede.
func (g *Manager) Port() (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.port, g.failure
}

func (g *Manager) ChangePort(p int) {
	g.mu.Lock()
	changes := p != g.port
	g.port = p
	g.mu.Unlock()
	if changes {
		g.lookNetwork(true)
		g.listen()
	}
}

// Red es la cuenta y la red local que ve este equipo ahora.
func (g *Manager) Network() (network.Account, network.Local) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.account, g.local
}

// mirarRed pone al día las direcciones propias. Dice si cambió la red.
func (g *Manager) lookNetwork(withAccount bool) bool {
	g.mu.Lock()
	c, port := g.account, g.port
	g.mu.Unlock()
	if withAccount {
		c = g.Account(g.ctx)
	}
	l := g.Local(port)
	g.mu.Lock()
	changes := !slices.Equal(l.Addresses, g.local.Addresses) || l.Router != g.local.Router || !slices.Equal(c.Yo.IPs, g.account.Yo.IPs)
	if c.Missing != "" && g.account.Yo.ID != "" { // Tailscale parado: sigue siendo el mismo equipo
		c.Yo.ID = g.account.Yo.ID
	}
	g.account, g.local = c, l
	f := g.card(c, l)
	if f.PeerNode == "" {
		f.PeerNode = g.m.Doc.Peers[g.yo].Card.V.PeerNode
	}
	myOne := g.m.Doc.Peers[g.yo]
	if len(c.Yo.IPs) == 0 { // Tailscale parado: sus direcciones no cambian, y harán falta al volver
		for _, d := range myOne.Card.V.Addresses {
			if ip, _, err := net.SplitHostPort(d); err == nil && network.OfTailscale(d) {
				f.Addresses = append(f.Addresses, net.JoinHostPort(ip, strconv.Itoa(port)))
			}
		}
	}
	name := myOne.Name.M.N == 0 && c.Yo.Name != "" && c.Yo.Name != myOne.Name.V && len(g.m.Doc.Members(g.yo)) == 1
	g.mu.Unlock()
	if changes || name {
		g.replace(func(m *memory) {
			if name {
				m.Doc.Peers[g.yo].Name.V = c.Yo.Name
			}
			m.Doc.Announce(g.yo, f)
		})
	}
	return changes
}

func (g *Manager) watchNetwork() {
	tic := time.NewTicker(5 * time.Second)
	defer tic.Stop()
	for n := 1; ; n++ {
		select {
		case <-g.ctx.Done():
			g.opening.Lock()
			_ = g.server.Listen(nil)
			g.opening.Unlock()
			g.mu.Lock()
			es := slices.Collect(maps.Keys(g.openedOnes))
			for _, c := range g.controls {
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
		_, failure := g.Port()
		if g.lookNetwork(n%12 == 0 || c.Missing != "" && n%2 == 0) {
			g.mu.Lock()
			for _, ch := range g.chases {
				warn(ch)
			}
			g.mu.Unlock()
		}
		if failure != nil && n%2 == 0 {
			g.listen()
		}
	}
}

func warn(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Cambios que cualquiera puede hacer en el grupo.

func (g *Manager) Sort(keys []string, mode string) {
	g.replace(func(m *memory) {
		if keys != nil {
			m.Doc.Sort(g.yo, keys)
		}
		if mode != "" {
			m.Doc.SetMode(g.yo, mode)
		}
	})
}

func (g *Manager) PauseAll(si bool) { g.replace(func(m *memory) { m.Doc.PauseAll(g.yo, si) }) }

func (g *Manager) Use(key string, si bool) {
	g.replace(func(m *memory) { m.Doc.Use(g.yo, key, si) })
}

func (g *Manager) Adjust(settings map[string]string) {
	g.replace(func(m *memory) {
		for k, v := range settings {
			if m.Doc.Settings[k].V != v {
				m.Doc.Adjust(g.yo, k, v)
			}
		}
	})
}

func (g *Manager) Colour(project string) {
	g.mu.Lock()
	_, changes := g.m.Doc.Clone().Colour(g.yo, project, time.Now().UnixMilli())
	g.mu.Unlock()
	if changes {
		g.replace(func(m *memory) { m.Doc.Colour(g.yo, project, time.Now().UnixMilli()) })
	}
}

// ConfirmarLimpieza deja que se borre lo que sobra con menos días. Solo lo pide una
// persona, y vale para todos los equipos del grupo de ahora.
func (g *Manager) ConfirmCleanup(seenList map[string]string) {
	g.replace(func(m *memory) { m.Doc.Confirm(g.yo, seenList) })
}

func (g *Manager) Confirmed(setting string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.m.Doc.Confirmed(g.yo, setting)
}

// Renombrar cambia el nombre de un equipo del grupo (R-14).
func (g *Manager) Rename(key, name string) error {
	name = strings.TrimSpace(name)
	if n := len([]rune(name)); n == 0 || n > 40 || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
		return errors.New("el nombre debe tener entre 1 y 40 letras")
	}
	fine := false
	g.replace(func(m *memory) { fine = m.Doc.Rename(g.yo, key, name) })
	if !fine {
		return fmt.Errorf("ya hay otro equipo que se llama %q", name)
	}
	return nil
}

// Quitar desvincula un equipo de todos. Si es este mismo, sale del grupo (R-16).
func (g *Manager) Remove(key string, erase bool) {
	if key != g.yo {
		g.Log("se desvincula %s", key)
		g.replace(func(m *memory) { m.Doc.Remove(key, group.Unlinked, erase) })
		return
	}
	g.Log("este equipo sale del grupo")
	g.replace(func(m *memory) {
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
		g.remainAlone(m, 0)
	})
	if g.OnLeave != nil {
		g.OnLeave()
	}
}

// quedarSolo vacía la lista. baja es el contador con el que lo dieron de baja.
func (g *Manager) remainAlone(m *memory, removal int64) {
	m.Doc = m.Doc.Drain(g.yo)
	e := m.Doc.Peers[g.yo]
	e.Removal = max(e.Joined, removal)
	g.before = map[string]group.Before{}
}

// quitado: el equipo de esta clave dice que se ha desvinculado a este.
func (g *Manager) removed(key string, r group.Rejection) {
	applied := false
	g.replace(func(m *memory) {
		if m.Doc.Member(g.yo, key) == nil || r.Removal < m.Doc.Peers[g.yo].Joined {
			return // ya lo sabía, o es una baja de antes de volver a vincularse
		}
		applied = true
		g.remainAlone(m, r.Removal)
		m.Notices = append(m.Notices, Notice{ID: random(6), Kind: NoticeUnlinked, When: time.Now().UnixMilli()})
	})
	if !applied {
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
	g.replace(func(m *memory) {
		m.Doc.Undo(union)
		m.Closed = true
	})
}

// Avisos que esperan a una persona, los más nuevos primero.
func (g *Manager) Notices() []Notice {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := slices.Clone(g.m.Notices)
	names := g.m.Doc.Names(g.yo)
	for _, u := range g.m.Doc.Unions {
		if u.Copy > 0 || u.Undone || !slices.Contains(u.Side, g.yo) || slices.Contains(g.m.SeenOnes, u.ID) || len(names) < 2 {
			continue
		}
		// Quien los unió pudo salir después: el aviso sigue hasta que alguien lo cierre.
		who := names[u.De]
		if e := g.m.Doc.Peers[u.De]; who == "" && e != nil {
			who = e.Name.V
		}
		r = append(r, Notice{ID: u.ID, Kind: NoticeLinked, Peer: u.De, Who: who, Union: u.ID, When: u.When})
	}
	for id, s := range g.askedOnes {
		r = append(r, Notice{ID: id, Kind: NoticeRequest, Peer: s.Key, Who: s.Name, When: s.since.UnixMilli()})
	}
	slices.SortFunc(r, func(a, b Notice) int { return int(b.When - a.When) })
	return r
}

func (g *Manager) DismissNotice(id string) {
	g.replace(func(m *memory) {
		m.Notices = slices.DeleteFunc(m.Notices, func(a Notice) bool { return a.ID == id })
		if m.Doc.Unions[id+"/0"] != nil && !slices.Contains(m.SeenOnes, id) {
			m.SeenOnes = append(m.SeenOnes, id)
		}
	})
}

// Responder contesta a un equipo que pide vincularse con este (R-26).
func (g *Manager) Answer(id string, si bool) bool {
	g.mu.Lock()
	s := g.askedOnes[id]
	delete(g.askedOnes, id)
	g.mu.Unlock()
	if s == nil {
		return false
	}
	s.response <- si
	return true
}

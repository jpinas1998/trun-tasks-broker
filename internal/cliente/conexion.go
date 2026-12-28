package cliente

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"trun/internal/config"
	"trun/internal/daemon"
)

const paciencia = 3 * time.Second // RF-11

type Conexion struct {
	net.Conn
	s        *bufio.Scanner
	apuntado chan bool // trund ha guardado el final del trabajo; falso si se fue antes
}

func (c *Conexion) Enviar(m daemon.Mensaje) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = c.Write(append(b, '\n'))
	return err
}

func (c *Conexion) Recibir() (daemon.Mensaje, error) {
	var m daemon.Mensaje
	if !c.s.Scan() {
		c.diApuntado(false)
		if err := c.s.Err(); err != nil {
			return m, err
		}
		return m, errors.New("trund cerró la conexión")
	}
	err := json.Unmarshal(c.s.Bytes(), &m)
	if m.T == "noted" {
		c.diApuntado(m.Error == "")
	}
	return m, err
}

func (c *Conexion) diApuntado(si bool) {
	select {
	case c.apuntado <- si:
	default:
	}
}

// Terminar cuenta el final de un trabajo y dice si trund lo ha guardado: uno que se está
// cerrando aún acepta el mensaje, y ya no lo lee. Otro lee de la conexión mientras tanto.
func (c *Conexion) Terminar(end daemon.Mensaje) bool {
	_ = c.SetWriteDeadline(time.Now().Add(time.Second))
	if c.Enviar(end) != nil {
		return false
	}
	select {
	case si := <-c.apuntado:
		return si
	case <-time.After(time.Second):
		return true // va despacio, pero está
	}
}

func marcar() (*Conexion, error) {
	n, err := net.DialTimeout("unix", daemon.Socket(), paciencia)
	if err != nil {
		return nil, err
	}
	s := bufio.NewScanner(n)
	s.Buffer(make([]byte, 64<<10), 32<<20)
	return &Conexion{n, s, make(chan bool, 1)}, nil
}

// preguntar envía el primer mensaje y exige respuesta en 3 s: un daemon colgado
// acepta conexiones pero no contesta.
func preguntar(m daemon.Mensaje) (*Conexion, daemon.Mensaje, error) {
	c, err := marcar()
	if err != nil {
		return nil, m, err
	}
	_ = c.SetDeadline(time.Now().Add(paciencia))
	if err = c.Enviar(m); err == nil {
		var r daemon.Mensaje
		if r, err = c.Recibir(); err == nil {
			_ = c.SetDeadline(time.Time{})
			return c, r, nil
		}
	}
	c.Close()
	return nil, m, err
}

// Pedir habla con trund y lo arranca si hace falta (RF-11).
func Pedir(m daemon.Mensaje) (*Conexion, daemon.Mensaje, error) {
	c, r, err := preguntar(m)
	if err == nil {
		return c, r, nil
	}
	if e := arrancar(); e != nil {
		return nil, r, e
	}
	limite := time.Now().Add(paciencia)
	for time.Now().Before(limite) {
		time.Sleep(20 * time.Millisecond)
		if c, r, err = preguntar(m); err == nil {
			return c, r, nil
		}
		var red net.Error
		if errors.As(err, &red) && red.Timeout() {
			break
		}
	}
	return nil, r, err
}

// Consultar hace una petición suelta.
func Consultar(m daemon.Mensaje) (daemon.Mensaje, error) {
	c, r, err := Pedir(m)
	if err != nil {
		return r, err
	}
	c.Close()
	if r.T == "error" {
		return r, errors.New(r.Error)
	}
	return r, nil
}

// deTrund son las variables con las que arranca trund.
var deTrund = []string{"HOME", "PATH", "USER", "TMPDIR", "XDG_RUNTIME_DIR", "TRUN_HOME", "TRUN_TAILSCALE", "TRUN_RED_PRUEBA", "TRUN_SIN_SERVICIO"}

const Servicio = "com.trun.trund"

func RutaServicio() string {
	h, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(h, "Library", "LaunchAgents", Servicio+".plist")
	}
	return filepath.Join(h, ".config", "systemd", "user", "trund.service")
}

func arrancar() error {
	if os.Getenv("TRUN_HOME") == "" {
		if _, err := os.Stat(RutaServicio()); err == nil {
			c := exec.Command("systemctl", "--user", "start", "trund")
			if runtime.GOOS == "darwin" {
				c = exec.Command("launchctl", "kickstart", "gui/"+strconv.Itoa(os.Getuid())+"/"+Servicio)
			}
			if c.Run() == nil {
				return nil
			}
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return err
	}
	c := exec.Command(exe, "daemon")
	c.Dir = "/"
	// El daemon no necesita el entorno del agente, que puede llevar secretos.
	for _, k := range deTrund {
		if v, ok := os.LookupEnv(k); ok {
			c.Env = append(c.Env, k+"="+v)
		}
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

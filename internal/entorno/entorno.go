// Package entorno lee las variables del terminal de la persona, para que un trabajo que
// llega de otro equipo encuentre lo mismo que ella: node, uv, flutter… (0003, R-17). Un
// servicio no las hereda.
package environ

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"trun/internal/shell"
)

const deadline = 5 * time.Second

// Escribir es `trun entorno <marca>`: lo que ve el terminal, entre dos marcas por si el
// arranque del shell escribe algo más.
func WriteFile(mark string) error {
	b, err := json.Marshal(os.Environ())
	if err != nil {
		return err
	}
	_, err = fmt.Printf("%s%s%s\n", mark, b, mark)
	return err
}

// Leer abre un shell como el del terminal y devuelve sus variables.
func Load(ctx context.Context, trun string) ([]string, error) {
	ctx, end := context.WithTimeout(ctx, deadline)
	defer end()
	mark := "trun-" + rand.Text()
	c := exec.CommandContext(ctx, Shell(), "-ilc", shell.Join([]string{trun, "entorno", mark}))
	var stdout bytes.Buffer
	c.Stdout = &stdout
	c.Dir = "/"
	if h, err := os.UserHomeDir(); err == nil {
		c.Dir = h
	}
	c.Env = cleaned(os.Environ())
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 200 * time.Millisecond // algo que quede en segundo plano no lo retiene
	err := c.Run()
	p := bytes.Split(stdout.Bytes(), []byte(mark))
	var env []string
	if len(p) < 3 || json.Unmarshal(p[1], &env) != nil {
		if err == nil {
			err = errors.New("no ha devuelto nada")
		}
		if ctx.Err() != nil {
			err = fmt.Errorf("tarda más de %s", deadline)
		}
		return nil, fmt.Errorf("no se pudo leer el entorno de tu terminal con %s: %w", Shell(), err)
	}
	return cleaned(env), nil
}

// limpio quita lo que es de un proceso concreto, no del terminal.
func cleaned(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(v string) bool {
		n, _, _ := strings.Cut(v, "=")
		return slices.Contains([]string{"PWD", "OLDPWD", "SHLVL", "_", "TRUN_JOB", "TRUN_CORES", "INVOCATION_ID", "JOURNAL_STREAM", "SYSTEMD_EXEC_PID", "MANAGERPID", "NOTIFY_SOCKET"}, n) ||
			strings.HasPrefix(n, "GIT_")
	})
}

// Shell es el de la persona; un servicio no siempre lo tiene en su entorno.
func Shell() string {
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	u, err := user.Current()
	if err == nil {
		if runtime.GOOS == "darwin" {
			b, _ := exec.Command("dscl", ".", "-read", "/Users/"+u.Username, "UserShell").Output()
			if _, s, ok := strings.Cut(strings.TrimSpace(string(b)), ": "); ok {
				return s
			}
		} else if b, err := os.ReadFile("/etc/passwd"); err == nil {
			for l := range strings.Lines(string(b)) {
				if c := strings.Split(strings.TrimSpace(l), ":"); len(c) == 7 && c[0] == u.Username && c[6] != "" {
					return c[6]
				}
			}
		}
	}
	return "/bin/sh"
}

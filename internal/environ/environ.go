// Package environ reads the variables of the person's terminal, so that a job that comes from
// another machine finds the same as they do: node, uv, flutter… (0003, R-17). A service does not
// inherit them.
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

// WriteFile is `trun environ <mark>`: what the terminal sees, between two marks in case the
// shell's start-up writes something else.
func WriteFile(mark string) error {
	b, err := json.Marshal(os.Environ())
	if err != nil {
		return err
	}
	_, err = fmt.Printf("%s%s%s\n", mark, b, mark)
	return err
}

// Load opens a shell like the terminal's and returns its variables.
func Load(ctx context.Context, trun string) ([]string, error) { return Read(ctx, trun, "-ilc") }

// Read is the same with a shell opened in another way: "-ic" does not read what is only read on
// logging in.
func Read(ctx context.Context, trun, flags string) ([]string, error) {
	ctx, end := context.WithTimeout(ctx, deadline)
	defer end()
	mark := "trun-" + rand.Text()
	c := exec.CommandContext(ctx, Shell(), flags, shell.Join([]string{trun, "environ", mark}))
	var stdout bytes.Buffer
	c.Stdout = &stdout
	c.Dir = "/"
	if h, err := os.UserHomeDir(); err == nil {
		c.Dir = h
	}
	c.Env = cleaned(os.Environ())
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 200 * time.Millisecond // something left in the background does not hold it
	err := c.Run()
	p := bytes.Split(stdout.Bytes(), []byte(mark))
	var env []string
	if len(p) < 3 || json.Unmarshal(p[1], &env) != nil {
		if err == nil {
			err = errors.New("it returned nothing")
		}
		if ctx.Err() != nil {
			err = fmt.Errorf("it takes longer than %s", deadline)
		}
		return nil, fmt.Errorf("your terminal's environment could not be read with %s: %w", Shell(), err)
	}
	return cleaned(env), nil
}

// cleaned removes what belongs to a specific process, not to the terminal.
func cleaned(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(v string) bool {
		n, _, _ := strings.Cut(v, "=")
		return slices.Contains([]string{"PWD", "OLDPWD", "SHLVL", "_", "TRUN_JOB", "TRUN_CORES", "INVOCATION_ID", "JOURNAL_STREAM", "SYSTEMD_EXEC_PID", "MANAGERPID", "NOTIFY_SOCKET"}, n) ||
			strings.HasPrefix(n, "GIT_")
	})
}

// Shell is the person's; a service does not always have it in its environment.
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

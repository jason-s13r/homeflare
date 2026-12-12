package main

import (
	"bufio"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// chromiumFlags start a headless Chromium for automation. The container is
// its sandbox (Chromium's own needs privileges a rootless container lacks);
// --remote-allow-origins lets the proxied DevTools socket in.
var chromiumFlags = []string{
	"--headless=new", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage",
	"--no-first-run", "--no-default-browser-check", "--disable-background-networking",
	"--disable-component-update", "--disable-sync", "--mute-audio", "--hide-scrollbars",
	"--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0", "--remote-allow-origins=*",
}

type chromium struct {
	addr, path string
	cmd        *exec.Cmd
	profile    string
	done       chan struct{}
}

func (c *chromium) Addr() string          { return c.addr }
func (c *chromium) Path() string          { return c.path }
func (c *chromium) Done() <-chan struct{} { return c.done }

// Kill ends the browser and every process it started.
func (c *chromium) Kill() {
	if c.cmd.Process != nil {
		_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
	}
}

// chromiumLauncher starts each browser with a profile of its own, deleted
// when it exits.
func chromiumLauncher(bin string) launcher {
	return func() (browser, error) {
		profile, err := os.MkdirTemp("", "browser-")
		if err != nil {
			return nil, err
		}
		args := append(append([]string{}, chromiumFlags...), "--user-data-dir="+profile, "about:blank")
		cmd := exec.Command(bin, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			os.RemoveAll(profile)
			return nil, err
		}
		c := &chromium{cmd: cmd, profile: profile, done: make(chan struct{})}
		found := make(chan string, 1)
		go func() {
			sc := bufio.NewScanner(stderr)
			var tail []string
			sent := false
			for sc.Scan() {
				line := sc.Text()
				if _, ws, ok := strings.Cut(line, "DevTools listening on "); ok && !sent {
					found <- strings.TrimSpace(ws)
					sent = true
				} else if !sent {
					tail = append(tail, line)
					if len(tail) > 5 {
						tail = tail[1:]
					}
				}
			}
			if !sent {
				found <- "error:" + strings.Join(tail, " | ")
			}
			_, _ = io.Copy(io.Discard, stderr)
		}()
		go func() {
			_ = cmd.Wait()
			c.Kill() // its children too
			os.RemoveAll(profile)
			close(c.done)
		}()
		select {
		case ws := <-found:
			if msg, bad := strings.CutPrefix(ws, "error:"); bad {
				c.Kill()
				return nil, fmt.Errorf("chromium exited: %s", msg)
			}
			u, err := url.Parse(ws)
			if err != nil {
				c.Kill()
				return nil, fmt.Errorf("chromium's DevTools address %q: %w", ws, err)
			}
			c.addr, c.path = u.Host, u.Path
			return c, nil
		case <-time.After(30 * time.Second):
			c.Kill()
			return nil, fmt.Errorf("chromium didn't start within 30 seconds")
		}
	}
}

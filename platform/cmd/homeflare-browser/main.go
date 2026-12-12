// Command homeflare-browser is Homeflare's browser service: Cloudflare's
// Browser Rendering for Workers' `browser` bindings, on headless Chromium.
// It speaks the API @cloudflare/puppeteer and @cloudflare/playwright use:
//
//	POST /v1/devtools/browser?keep_alive=ms  a new session: {"sessionId"}
//	GET  /v1/devtools/browser/{id}           (WebSocket) the session's
//	                                         Chrome DevTools Protocol
//	GET  /v1/sessions, /v1/limits, /v1/history
//
// Each session is a Chromium process of its own, with its own profile. A
// session ends when the browser is closed, or after keep_alive (default 60
// seconds, at most 10 minutes) without DevTools traffic. Sessions belong to
// the Worker named by the X-Homeflare-App header, which the binding sets.
//
// GET /stats reports sessions for the Dashboard.
//
// Settings (environment):
//
//	HOMEFLARE_BROWSER_LISTEN    listen address (default :8080)
//	HOMEFLARE_BROWSER_SESSIONS  browsers at once (default: one per 4 GB of
//	                            memory, at least 1)
//	HOMEFLARE_BROWSER_CHROMIUM  the Chromium binary (default chromium)
package main

import (
	"bufio"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

func envInt(name string, fallback int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return fallback
}

// defaultSessions is one browser per 4 GB of the machine's memory.
func defaultSessions() int {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 2
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(sc.Text(), "MemTotal:"); ok {
			kb, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(rest), " kB"))
			return max(1, kb/(4<<20))
		}
	}
	return 2
}

func main() {
	chromium := os.Getenv("HOMEFLARE_BROWSER_CHROMIUM")
	if chromium == "" {
		chromium = "chromium"
	}
	s := newServer(envInt("HOMEFLARE_BROWSER_SESSIONS", defaultSessions()), chromiumLauncher(chromium))
	go s.reap(5 * time.Second)
	addr := os.Getenv("HOMEFLARE_BROWSER_LISTEN")
	if addr == "" {
		addr = ":8080"
	}
	log.Printf("homeflare-browser listening on %s (%d browsers at once)", addr, s.max)
	log.Fatal(http.ListenAndServe(addr, s.routes()))
}

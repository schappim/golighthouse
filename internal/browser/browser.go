// Package browser finds Chrome and drives it over the DevTools protocol,
// which the WebMCP check needs: tools are registered by page scripts, so
// they only exist once a real browser has loaded the page.
package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golighthouse/internal/agentready"
)

// FindChrome looks for an installed Chrome, Chromium or Edge. It honours
// CHROME_PATH first, the variable Lighthouse itself reads.
func FindChrome() string {
	if p := os.Getenv("CHROME_PATH"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		for _, root := range []string{"/Applications", filepath.Join(os.Getenv("HOME"), "Applications")} {
			candidates = append(candidates,
				root+"/Google Chrome.app/Contents/MacOS/Google Chrome",
				root+"/Chromium.app/Contents/MacOS/Chromium",
				root+"/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary",
				root+"/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
				root+"/Brave Browser.app/Contents/MacOS/Brave Browser")
		}
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if root != "" {
				candidates = append(candidates,
					filepath.Join(root, `Google\Chrome\Application\chrome.exe`),
					filepath.Join(root, `Microsoft\Edge\Application\msedge.exe`))
			}
		}
	default:
		for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge"} {
			if p, err := exec.LookPath(name); err == nil {
				return p
			}
		}
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// Session is a running headless Chrome with one tab.
type Session struct {
	cmd     *exec.Cmd
	dataDir string
	ws      *wsConn
	session string

	mu      sync.Mutex
	nextID  int
	pending map[int]chan cdpMessage
	events  chan cdpMessage
	closed  chan struct{}
	readErr error

	// Settle is how long to wait after the load event for scripts to
	// register their tools.
	Settle time.Duration
	// LoadTimeout bounds a page load.
	LoadTimeout time.Duration
	navMu       sync.Mutex
}

type cdpMessage struct {
	ID        int             `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// NoSandbox reports whether Chrome must run without its sandbox: as root
// on Linux (containers, CI), where the sandbox refuses to start.
func NoSandbox() bool {
	if os.Getenv("GOLIGHTHOUSE_NO_SANDBOX") != "" {
		return true
	}
	return runtime.GOOS == "linux" && os.Geteuid() == 0
}

// Start launches headless Chrome and opens a tab.
func Start(ctx context.Context, chromePath, userAgent string) (*Session, error) {
	dir, err := os.MkdirTemp("", "golighthouse-chrome-")
	if err != nil {
		return nil, err
	}
	args := []string{
		"--headless=new", "--remote-debugging-port=0", "--user-data-dir=" + dir,
		"--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-gpu",
		"--mute-audio", "--hide-scrollbars", "--disable-background-networking", "--disable-sync",
		"--window-size=1350,940",
	}
	if NoSandbox() {
		args = append(args, "--no-sandbox", "--disable-dev-shm-usage")
	}
	if userAgent != "" {
		args = append(args, "--user-agent="+userAgent)
	}
	args = append(args, "about:blank")
	cmd := exec.Command(chromePath, args...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("could not start Chrome at %s: %v", chromePath, err)
	}
	s := &Session{cmd: cmd, dataDir: dir, pending: map[int]chan cdpMessage{}, events: make(chan cdpMessage, 256),
		closed: make(chan struct{}), Settle: 1500 * time.Millisecond, LoadTimeout: 30 * time.Second}

	// Chrome prints "DevTools listening on ws://127.0.0.1:PORT/..." once ready.
	wsURL := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		sent := false
		for sc.Scan() {
			if line := sc.Text(); !sent && strings.Contains(line, "DevTools listening on ") {
				wsURL <- strings.TrimSpace(line[strings.Index(line, "ws://"):])
				sent = true
			}
		}
		if !sent {
			close(wsURL)
		}
	}()
	select {
	case u, ok := <-wsURL:
		if !ok {
			s.Close()
			return nil, errors.New("Chrome exited before its DevTools endpoint was ready")
		}
		if s.ws, err = dialWS(u, 10*time.Second); err != nil {
			s.Close()
			return nil, fmt.Errorf("could not connect to Chrome: %v", err)
		}
	case <-time.After(30 * time.Second):
		s.Close()
		return nil, errors.New("Chrome did not start within 30s")
	case <-ctx.Done():
		s.Close()
		return nil, ctx.Err()
	}
	go s.readLoop()

	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := s.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &created); err != nil {
		s.Close()
		return nil, err
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := s.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": created.TargetID, "flatten": true}, &attached); err != nil {
		s.Close()
		return nil, err
	}
	s.session = attached.SessionID
	// Only Page events are enabled, so the event queue carries load events
	// and little else.
	if err := s.call(ctx, s.session, "Page.enable", nil, nil); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.call(ctx, s.session, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": webMCPRecorder}, nil); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Session) readLoop() {
	defer close(s.closed)
	for {
		raw, err := s.ws.ReadMessage()
		if err != nil {
			s.mu.Lock()
			s.readErr = err
			for id, ch := range s.pending {
				close(ch)
				delete(s.pending, id)
			}
			s.mu.Unlock()
			return
		}
		var msg cdpMessage
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		if msg.ID != 0 {
			s.mu.Lock()
			ch := s.pending[msg.ID]
			delete(s.pending, msg.ID)
			s.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
			continue
		}
		select {
		case s.events <- msg:
		default: // nobody is listening for events right now
		}
	}
}

func (s *Session) call(ctx context.Context, session, method string, params any, out any) error {
	s.mu.Lock()
	if s.readErr != nil {
		s.mu.Unlock()
		return fmt.Errorf("Chrome connection closed: %v", s.readErr)
	}
	s.nextID++
	id := s.nextID
	ch := make(chan cdpMessage, 1)
	s.pending[id] = ch
	s.mu.Unlock()

	req := map[string]any{"id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if session != "" {
		req["sessionId"] = session
	}
	raw, _ := json.Marshal(req)
	if err := s.ws.WriteText(raw); err != nil {
		return err
	}
	select {
	case msg, ok := <-ch:
		if !ok {
			return errors.New("Chrome connection closed")
		}
		if msg.Error != nil {
			return fmt.Errorf("%s: %s", method, msg.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(msg.Result, out)
		}
		return nil
	case <-time.After(60 * time.Second):
		return fmt.Errorf("%s: no reply from Chrome", method)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// navigate loads a URL and waits for its load event.
func (s *Session) navigate(ctx context.Context, pageURL string) error {
	for len(s.events) > 0 {
		<-s.events
	}
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if err := s.call(ctx, s.session, "Page.navigate", map[string]any{"url": pageURL}, &nav); err != nil {
		return err
	}
	if nav.ErrorText != "" {
		return errors.New(nav.ErrorText)
	}
	deadline := time.After(s.LoadTimeout)
	for {
		select {
		case ev := <-s.events:
			if ev.Method == "Page.loadEventFired" {
				return nil
			}
		case <-deadline:
			return nil // a page that never finishes loading may still have registered tools
		case <-s.closed:
			return errors.New("Chrome exited")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *Session) evaluate(ctx context.Context, expr string, out any) error {
	var res struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	err := s.call(ctx, s.session, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": true}, &res)
	if err != nil {
		return err
	}
	if res.ExceptionDetails != nil {
		return errors.New(res.ExceptionDetails.Text)
	}
	return json.Unmarshal(res.Result.Value, out)
}

// WebMCP loads a page and reports the tools it registered.
func (s *Session) WebMCP(ctx context.Context, pageURL string) (*agentready.WebMCPResult, error) {
	s.navMu.Lock()
	defer s.navMu.Unlock()
	if err := s.navigate(ctx, pageURL); err != nil {
		return nil, err
	}
	select {
	case <-time.After(s.Settle):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var raw string
	if err := s.evaluate(ctx, webMCPCollect, &raw); err != nil {
		return nil, err
	}
	var res agentready.WebMCPResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return nil, err
	}
	if res.Tools == nil {
		res.Tools = []agentready.WebMCPTool{}
	}
	return &res, nil
}

// Close stops Chrome and removes its temporary profile.
func (s *Session) Close() {
	if s.ws != nil {
		_ = s.call(context.Background(), "", "Browser.close", nil, nil)
		s.ws.Close()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		done := make(chan struct{})
		go func() { _ = s.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = s.cmd.Process.Kill()
			<-done
		}
	}
	os.RemoveAll(s.dataDir)
}

// webMCPRecorder runs before any page script. It records every tool the
// page registers. Where Chrome has the WebMCP API it wraps the real
// methods; where it does not, it supplies a stand-in modelContext so pages
// that feature-detect still register their tools.
const webMCPRecorder = `(() => {
  if (window.__golighthouse) return;
  const rec = { tools: [], native: false };
  Object.defineProperty(window, '__golighthouse', { value: rec, enumerable: false });
  const add = (tool, via) => {
    try {
      if (!tool || !tool.name) return;
      const name = String(tool.name);
      if (rec.tools.some(t => t.name === name)) return;
      rec.tools.push({ name, description: String(tool.description || ''), hasSchema: !!tool.inputSchema, via });
    } catch (e) {}
  };
  const addAll = (ctx, via) => { try { ((ctx && ctx.tools) || []).forEach(t => add(t, via)); } catch (e) {} };
  const wrap = (target, via) => {
    for (const holder of [target, Object.getPrototypeOf(target)]) {
      if (!holder) continue;
      try {
        const reg = holder.registerTool;
        if (typeof reg === 'function' && !reg.__glh) {
          const w = function (tool) { add(tool, via); return reg.apply(this, arguments); };
          w.__glh = true; holder.registerTool = w;
        }
        const prov = holder.provideContext;
        if (typeof prov === 'function' && !prov.__glh) {
          const w = function (ctx) { addAll(ctx, via); return prov.apply(this, arguments); };
          w.__glh = true; holder.provideContext = w;
        }
      } catch (e) {}
    }
  };
  const standIn = (via) => ({
    registerTool(tool) { add(tool, via); return Promise.resolve(); },
    unregisterTool() { return Promise.resolve(); },
    provideContext(ctx) { addAll(ctx, via); return Promise.resolve(); },
    clearContext() {},
  });
  for (const [owner, via] of [[document, 'document.modelContext'], [navigator, 'navigator.modelContext']]) {
    let existing;
    try { existing = owner.modelContext; } catch (e) {}
    if (existing) { rec.native = true; wrap(existing, via); continue; }
    try { Object.defineProperty(owner, 'modelContext', { value: standIn(via), configurable: true }); } catch (e) {}
  }
})();`

const webMCPCollect = `JSON.stringify({ tools: (window.__golighthouse || { tools: [] }).tools, native: !!(window.__golighthouse || {}).native })`

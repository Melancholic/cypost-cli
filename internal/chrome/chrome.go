// Package chrome drives one tab of an installed Chrome or Edge over the DevTools
// protocol. Every run gets a fresh temporary profile that is deleted afterwards,
// so no customer data stays behind in a browser profile.
package chrome

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type Tab struct {
	cmd     *exec.Cmd
	dir     string
	ws      *conn
	exited  chan struct{}
	mu      sync.Mutex
	id      int
	waiting map[int]chan reply
	closed  error
}

type reply struct {
	Result json.RawMessage
	Err    error
}

// Find returns the path of an installed browser.
func Find() (string, error) {
	if p := os.Getenv("CYPOST_BROWSER"); p != "" {
		return p, nil
	}
	var paths []string
	switch runtime.GOOS {
	case "windows":
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if d := os.Getenv(env); d != "" {
				paths = append(paths, filepath.Join(d, `Google\Chrome\Application\chrome.exe`))
			}
		}
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
			if d := os.Getenv(env); d != "" {
				paths = append(paths, filepath.Join(d, `Microsoft\Edge\Application\msedge.exe`))
			}
		}
	case "darwin":
		paths = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"}
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	for _, n := range []string{"chromium-headless-shell", "chrome-headless-shell", "google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge"} {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	return "", errors.New("Chrome or Edge was not found; set CYPOST_BROWSER to its path")
}

// Open starts the browser. extra holds additional command-line flags.
func Open(ctx context.Context, show bool, extra ...string) (*Tab, error) {
	bin, err := Find()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "cypost-")
	if err != nil {
		return nil, err
	}
	args := []string{"--remote-debugging-port=0", "--user-data-dir=" + dir, "--no-first-run", "--no-default-browser-check",
		"--disable-extensions", "--disable-sync", "--window-size=1280,1000"}
	if !show {
		args = append(args, "--headless=new")
	}
	args = append(append(args, extra...), "about:blank")
	t := &Tab{cmd: exec.Command(bin, args...), dir: dir, exited: make(chan struct{}), waiting: map[int]chan reply{}}
	if err := t.cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("could not start the browser: %w", err)
	}
	go func() { t.cmd.Wait(); close(t.exited) }()
	if err := t.connect(ctx); err != nil {
		t.Close()
		return nil, err
	}
	return t, nil
}

func (t *Tab) connect(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		if b, err := os.ReadFile(filepath.Join(t.dir, "DevToolsActivePort")); err == nil {
			port, _, _ := strings.Cut(string(b), "\n")
			if u := pageURL(ctx, strings.TrimSpace(port)); u != "" {
				if t.ws, err = dial(u); err != nil {
					return err
				}
				go t.loop()
				_, err = t.Call(ctx, "Page.enable", nil)
				return err
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the browser did not become ready: %w", ctx.Err())
		case <-t.exited:
			return errors.New("the browser closed right after starting")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func pageURL(ctx context.Context, port string) string {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:"+port+"/json/list", nil)
	if err != nil {
		return ""
	}
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var list []struct {
		Type string
		URL  string `json:"webSocketDebuggerUrl"`
	}
	if json.NewDecoder(resp.Body).Decode(&list) != nil {
		return ""
	}
	for _, x := range list {
		if x.Type == "page" {
			return x.URL
		}
	}
	return ""
}

func (t *Tab) loop() {
	for {
		b, err := t.ws.read()
		if err != nil {
			t.mu.Lock()
			t.closed = fmt.Errorf("the browser was closed: %w", err)
			for id, ch := range t.waiting {
				ch <- reply{Err: t.closed}
				delete(t.waiting, id)
			}
			t.mu.Unlock()
			return
		}
		var m struct {
			ID     int
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if json.Unmarshal(b, &m) != nil || m.ID == 0 {
			continue
		}
		t.mu.Lock()
		ch := t.waiting[m.ID]
		delete(t.waiting, m.ID)
		t.mu.Unlock()
		if ch != nil {
			r := reply{Result: m.Result}
			if m.Error != nil {
				r.Err = errors.New(m.Error.Message)
			}
			ch <- r
		}
	}
}

func (t *Tab) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	ch := make(chan reply, 1)
	t.mu.Lock()
	if t.closed != nil {
		t.mu.Unlock()
		return nil, t.closed
	}
	t.id++
	id := t.id
	t.waiting[id] = ch
	t.mu.Unlock()
	b, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if err := t.ws.write(1, b); err != nil {
		return nil, err
	}
	select {
	case r := <-ch:
		return r.Result, r.Err
	case <-ctx.Done():
		t.mu.Lock()
		delete(t.waiting, id)
		t.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (t *Tab) Navigate(ctx context.Context, url string) error {
	b, err := t.Call(ctx, "Page.navigate", map[string]any{"url": url})
	if err != nil {
		return err
	}
	var r struct{ ErrorText string }
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	if r.ErrorText != "" {
		return fmt.Errorf("could not open %s: %s", url, r.ErrorText)
	}
	for {
		var ready string
		if err := t.Eval(ctx, "document.readyState", &ready); err == nil && ready == "complete" {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s did not finish loading: %w", url, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Eval runs JavaScript, awaits a promise if there is one, and decodes the value.
func (t *Tab) Eval(ctx context.Context, js string, out any) error {
	b, err := t.Call(ctx, "Runtime.evaluate", map[string]any{"expression": js, "awaitPromise": true, "returnByValue": true})
	if err != nil {
		return err
	}
	var r struct {
		Result    struct{ Value json.RawMessage }
		Exception *struct {
			Text      string
			Exception struct{ Description string }
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	if r.Exception != nil {
		return fmt.Errorf("script error: %s %s", r.Exception.Text, r.Exception.Exception.Description)
	}
	if out == nil || len(r.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(r.Result.Value, out)
}

// Close ends the browser and deletes its temporary profile.
func (t *Tab) Close() {
	if t.ws != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		t.Call(ctx, "Browser.close", nil)
		cancel()
	}
	select {
	case <-t.exited:
	case <-time.After(5 * time.Second):
		t.cmd.Process.Kill()
		<-t.exited
	}
	if t.ws != nil {
		t.ws.c.Close()
	}
	// Windows may hold files for a moment after the process has ended.
	for i := 0; i < 20 && os.RemoveAll(t.dir) != nil; i++ {
		time.Sleep(250 * time.Millisecond)
	}
}

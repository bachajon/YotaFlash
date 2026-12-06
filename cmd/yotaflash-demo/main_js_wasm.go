// Command yotaflash-demo runs the desktop HTTP handlers in a browser worker.
package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"syscall/js"

	"github.com/bachajon/YotaFlash/webui"
)

const host = "virtual.local"

func main() {
	handler := webui.NewBrowserDemo(host, os.Getenv("YOTAFLASH_DEMO_TOKEN"))
	js.Global().Set("serveDemo", js.FuncOf(func(_ js.Value, args []js.Value) any {
		go serve(handler, args[0], args[1])
		return nil
	}))
	js.Global().Call("postMessage", "ready")
	select {}
}

// Each browser request has a dedicated MessagePort. Flushed writes reach the
// browser immediately, including the application's ordinary event streams.
type response struct {
	port    js.Value
	header  http.Header
	started bool
}

func (w *response) Header() http.Header { return w.header }

func (w *response) WriteHeader(status int) {
	if w.started {
		return
	}
	w.started = true
	headers := map[string]any{}
	for name := range w.header {
		headers[name] = w.header.Get(name)
	}
	w.port.Call("postMessage", map[string]any{"status": status, "headers": headers})
}

func (w *response) Flush() { w.WriteHeader(http.StatusOK) }

func (w *response) Write(data []byte) (int, error) {
	w.Flush()
	chunk := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(chunk, data)
	w.port.Call("postMessage", chunk, []any{chunk.Get("buffer")})
	return len(data), nil
}

func serve(handler http.Handler, input, port js.Value) {
	ctx, cancel := context.WithCancel(context.Background())
	stop := js.FuncOf(func(js.Value, []js.Value) any { cancel(); return nil })
	port.Set("onmessage", stop)
	w := &response{port: port, header: make(http.Header)}
	defer func() {
		if recovered := recover(); recovered != nil {
			js.Global().Get("console").Call("error", fmt.Sprint(recovered))
			if !w.started {
				http.Error(w, "virtual ECU request failed", http.StatusInternalServerError)
			}
		}
		w.Flush()
		port.Call("postMessage", "end")
		port.Call("close")
		stop.Release()
		cancel()
	}()

	path := input.Get("path").String()
	if !strings.HasPrefix(path, "/api/") {
		http.Error(w, "unknown demo endpoint", http.StatusNotFound)
		return
	}
	var data []byte
	if body := input.Get("body"); body.Truthy() {
		data = make([]byte, body.Get("byteLength").Int())
		js.CopyBytesToGo(data, body)
	}
	req, err := http.NewRequestWithContext(ctx, input.Get("method").String(), "http://"+host+path, bytes.NewReader(data))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.Header.Set("Content-Type", input.Get("contentType").String())
	req.Header.Set("X-YF-Token", input.Get("token").String())
	handler.ServeHTTP(w, req)
}

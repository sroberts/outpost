// Command echoapp is the service the browser test puts behind the gateway. It
// reports what reached it, so the test can see from inside the app what the
// gateway passed on and what it kept back: the identity headers, and whether
// any Outpost cookie got through.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
)

func main() {
	port := flag.Int("port", 0, "TCP port to listen on")
	flag.Parse()

	mux := http.NewServeMux()
	mux.HandleFunc("/up", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	// A page on the app's own origin that tries to frame the portal, which
	// the portal's frame-ancestors must refuse.
	mux.HandleFunc("/frame", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><title>frame</title><iframe id="portal" src=%q></iframe>`, r.URL.Query().Get("src"))
	})
	// Just enough of MCP's Streamable HTTP for the connect page's check:
	// initialize, the notification after it, and one tool.
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			return
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var result string
		switch msg.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "e2e")
			result = `{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"echo","version":"1"}}`
		case "tools/list":
			result = `{"tools":[{"name":"echo","description":"Says it back","inputSchema":{"type":"object","properties":{"text":{"type":"string"}}}}]}`
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, msg.ID, result)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		seen := map[string]any{"headers": map[string]string{}, "cookies": []string{}}
		for name, v := range r.Header {
			if strings.HasPrefix(strings.ToLower(name), "x-outpost-") {
				seen["headers"].(map[string]string)[name] = strings.Join(v, ", ")
			}
		}
		for _, c := range r.Cookies() {
			seen["cookies"] = append(seen["cookies"].([]string), c.Name)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		b, _ := json.Marshal(seen) // a map of strings always encodes
		fmt.Fprintf(w, "<!doctype html><title>echo</title><pre id=\"seen\">%s</pre>", htmlEscape(string(b)))
	})
	if err := http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", *port), mux); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

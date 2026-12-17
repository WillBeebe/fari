package stage

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Routes contains complete, already rendered responses. HTTP requests never
// run the Fari program or touch the handsets.
type Routes map[string]string

var routePath = regexp.MustCompile("^/[a-zA-Z0-9/_-]*$")

// Serve registers one route. The runtime decides when to start listening.
func (s *Session) Serve(line int, path string, payload []uint16) error {
	if !routePath.MatchString(path) {
		return fmt.Errorf("line %d: invalid route %q", line, path)
	}
	if _, exists := s.routes[path]; exists {
		return fmt.Errorf("line %d: duplicate route %q", line, path)
	}
	if maxSymbols := s.version.bounds().StreamSymbols; len(payload) == 0 || len(payload) > maxSymbols {
		return fmt.Errorf("line %d: serve requires 2 to %d symbols", line, maxSymbols)
	}
	var buf strings.Builder
	if err := WriteText(&buf, "say", payload); err != nil {
		return fmt.Errorf("line %d: %w", line, err)
	}
	if s.routes == nil {
		s.routes = make(Routes)
	}
	s.routes[path] = buf.String()
	if s.performance != nil {
		// Serve is called in instruction order, independent of map iteration.
		s.performance.Event("serve", strconv.Itoa(line), path, s.routes[path])
	}
	return nil
}

// ServeHTTP matches literal paths without ServeMux redirects or unescaping.
func (routes Routes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, found := routes[r.URL.EscapedPath()]
	status := http.StatusOK
	switch {
	case !found:
		status, body = http.StatusNotFound, "Not Found\n"
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		status, body = http.StatusMethodNotAllowed, "Method Not Allowed\n"
		w.Header().Set("Allow", "GET, HEAD")
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		io.WriteString(w, body)
	}
}

// Listen publishes a snapshot of the finished program's routes on IPv4 loopback.
// Port zero requests a free port from the operating system.
func Listen(routes Routes, port int, stderr io.Writer) error {
	if port < 0 || port > 65535 {
		return errors.New("port must be between 0 and 65535")
	}
	if len(routes) == 0 {
		return errors.New("no routes to serve")
	}
	srv := http.Server{
		Handler:           maps.Clone(routes),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	defer ln.Close()
	if _, err = fmt.Fprintf(stderr, "http://%s/\n", ln.Addr()); err != nil {
		return err
	}
	return srv.Serve(ln)
}

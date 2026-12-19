package server

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// The React application and its stylesheet are built by Vite into
// web/dist and embedded here. The templates are server-rendered.
//
//go:embed web/templates/*.html web/dist
var webFS embed.FS

// pageFiles are the templates rendered by the server. login and setup are
// complete pages combined with the layout; app is the shell the React
// application mounts into.
var pageFiles = []string{"login", "setup", "app"}

// templates holds one parsed set per page.
var templates = func() map[string]*template.Template {
	funcs := template.FuncMap{
		"year": func() int { return time.Now().Year() },
		"hasPrefix": func(s, prefix string) bool {
			return strings.HasPrefix(s, prefix)
		},
		"initial": func(s string) string {
			for _, r := range strings.TrimSpace(s) {
				return string(r)
			}
			return "?"
		},
		// jsonAttr renders a value as a JSON string that is safe inside an
		// HTML <script type="application/json"> block. It is produced with
		// encoding/json, never by concatenating template values.
		"jsonAttr": func(v any) template.JS {
			b, err := json.Marshal(v)
			if err != nil {
				return template.JS("null")
			}
			return template.JS(b)
		},
	}
	out := make(map[string]*template.Template, len(pageFiles))
	for _, name := range pageFiles {
		t := template.New(entryTemplate(name)).Funcs(funcs)
		files := []string{"web/templates/" + name + ".html"}
		if name != "app" {
			files = append([]string{"web/templates/layout.html"}, files...)
		}
		t = template.Must(t.ParseFS(webFS, files...))
		out[name] = t
	}
	return out
}()

// entryTemplate names the template to execute for one page. login and setup
// are wrapped by the layout; app.html is a whole document of its own.
func entryTemplate(page string) string {
	if page == "app" {
		return "content"
	}
	return "layout"
}

// render writes one page. The response is never cached, so a configuration
// change shows up on the next load.
func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, data map[string]any) {
	t, ok := templates[name]
	if !ok {
		s.log.Error("unknown template", "name", name)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if data == nil {
		data = map[string]any{}
	}
	data["CSRFToken"] = pageCSRFToken(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := t.ExecuteTemplate(w, entryTemplate(name), data); err != nil {
		s.log.Error("render template", "name", name, "err", err)
	}
}

// pageCSRFToken returns the CSRF token to embed in a page.
//
// A page behind requireAuth uses the token the session was resolved with, so
// the token in the page always matches the session even when the browser
// holds two cookie names at once. The public pages have no session and read
// the cookie directly.
func pageCSRFToken(r *http.Request) string {
	if sess := sessionFrom(r); sess != nil && sess.CSRFRaw != "" {
		return sess.CSRFRaw
	}
	return csrfFromCookie(r)
}

// csrfFromCookie returns the CSRF token for the page script. It reads both
// cookie names, because the name depends on whether the connection is
// secure.
func csrfFromCookie(r *http.Request) string {
	for _, name := range []string{hostCSRFCookie, csrfCookie} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			return c.Value
		}
	}
	return ""
}

// handleAsset serves the embedded CSS and JS.
func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	clean := path.Clean(r.URL.Path)
	name := strings.TrimPrefix(clean, "/assets/")
	// path.Clean already collapses "..", so the only way out of /assets/ is a
	// path that did not start with it.
	if name == "" || name == clean || strings.Contains(name, "/") {
		http.NotFound(w, r)
		return
	}
	body, err := fs.ReadFile(webFS, "web/dist/"+name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch path.Ext(name) {
	case ".css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case ".js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case ".svg":
		w.Header().Set("Content-Type", "image/svg+xml")
	case ".woff2":
		w.Header().Set("Content-Type", "font/woff2")
	case ".map":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	default:
		http.NotFound(w, r)
		return
	}
	// The files are embedded in the binary and change with every build, so the
	// browser must revalidate. The ETag is a content hash, never the length.
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(body)
}

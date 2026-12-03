// kernel/uipage.go

package kernel

import (
	"embed"
	"net/http"
)

//go:embed ui/index.html ui/app.js ui/style.css
var uiFiles embed.FS

// serveUI serves the admin page. The files are static and carry no secrets;
// every call the page makes to the admin API needs a token, which the person
// types in and which stays in that browser tab.
func (k *Kernel) serveUI(file, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := uiFiles.ReadFile("ui/" + file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", contentType)
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		_, _ = w.Write(data)
	}
}

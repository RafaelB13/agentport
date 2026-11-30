package companion

import (
	"net/http"
	"strings"
)

// ServePanelPage writes the panel page for the base path prefix, with the
// panel's Content-Security-Policy. The standalone connect screen is served by
// the same function, so both pages carry the same protections.
func ServePanelPage(w http.ResponseWriter, r *http.Request, prefix string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Vary", "Accept-Language")
	w.Header().Set("Content-Security-Policy", panelCSP)
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	page, err := dashboardFiles.ReadFile("ui/index.html")
	if err != nil {
		http.Error(w, "dashboard unavailable", http.StatusInternalServerError)
		return
	}
	_, _ = w.Write([]byte(renderDashboard(string(page), prefix, dashboardLanguage(r))))
}

// ServePanelAsset writes an embedded asset of the panel requested under
// prefix+"/assets/". It reports false, writing nothing, for any other request.
func ServePanelAsset(w http.ResponseWriter, r *http.Request, prefix string) bool {
	if !strings.HasPrefix(r.URL.Path, prefix+"/assets/") || r.Method != http.MethodGet {
		return false
	}
	name := strings.TrimPrefix(r.URL.Path, prefix+"/")
	asset, err := dashboardFiles.ReadFile("ui/" + name)
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	w.Header().Set("Content-Type", assetContentType(name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(asset)
	return true
}

// PanelRequestAllowed is the check every changing panel request passes: no
// cross-site fetch, and a JSON body that a plain HTML form cannot send.
func PanelRequestAllowed(r *http.Request) bool { return panelRequestAllowed(r) }

// connectScreenAPI answers "Connect to a server": it makes sure the standalone
// connect screen runs and returns its URL for the panel to open.
func (c *ControlServer) connectScreenAPI(w http.ResponseWriter, r *http.Request, options ControlOptions) {
	if !panelRequestAllowed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if options.ConnectScreen == nil {
		http.NotFound(w, r)
		return
	}
	url, err := options.ConnectScreen()
	if err != nil {
		http.Error(w, "the connect screen could not start", http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]string{"url": url})
}

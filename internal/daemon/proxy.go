package daemon

import (
	"errors"
	"net/http"

	"github.com/rafaelb13/agentport/internal/namedurl"
)

// maxRoutesBody bounds a pushed route table (MaxRoutes routes fit well within it).
const maxRoutesBody = 64 * 1024

// RoutesResponse answers a route push with the proxy's status, from which the
// Companion builds its named URLs.
type RoutesResponse struct {
	Proxy namedurl.Status `json:"proxy"`
}

// ProxyInfo is what GET /v1/control/proxy returns: the status and every named
// address, for `agentport hosts`.
type ProxyInfo struct {
	Status    namedurl.Status `json:"status"`
	Hostnames []string        `json:"hostnames"`
}

// rebindRequest moves the proxy to other ports.
type rebindRequest struct {
	Preferred *int `json:"preferred_port,omitempty"`
	Fallback  int  `json:"fallback_port"`
}

// routes replaces the route table of one profile (POST /v1/control/routes).
func (d *Daemon) routes(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if d.Proxy == nil {
		http.Error(w, "named addresses are off in this bridge", http.StatusServiceUnavailable)
		return
	}
	var table namedurl.Table
	if !decodeJSON(w, r, maxRoutesBody, &table) {
		return
	}
	if err := d.Proxy.SetRoutes(table); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, namedurl.ErrLabelInUse) {
			status = http.StatusConflict
		}
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, RoutesResponse{Proxy: d.Proxy.Status()})
}

// removeRoutes forgets a profile's routes (POST /v1/control/routes/remove).
func (d *Daemon) removeRoutes(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var request struct {
		Profile string `json:"profile"`
	}
	if !decodeJSON(w, r, 4*1024, &request) {
		return
	}
	if d.Proxy != nil {
		d.Proxy.RemoveRoutes(request.Profile)
	}
	writeJSON(w, map[string]bool{"removed": true})
}

// proxy reports the proxy (GET) or moves it to other ports (POST).
func (d *Daemon) proxy(w http.ResponseWriter, r *http.Request) {
	if d.Proxy == nil {
		http.Error(w, "named addresses are off in this bridge", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, ProxyInfo{Status: d.Proxy.Status(), Hostnames: d.Proxy.Hostnames()})
	case http.MethodPost:
		var request rebindRequest
		if !decodeJSON(w, r, 4*1024, &request) {
			return
		}
		preferred := d.Proxy.Status().Preferred
		if request.Preferred != nil {
			preferred = *request.Preferred
		}
		if request.Fallback < 1 || request.Fallback > 65535 || preferred < 0 || preferred > 65535 {
			http.Error(w, "ports must be between 1 and 65535", http.StatusBadRequest)
			return
		}
		_ = d.Proxy.Rebind(preferred, request.Fallback)
		writeJSON(w, ProxyInfo{Status: d.Proxy.Status(), Hostnames: d.Proxy.Hostnames()})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

package namedurl

import (
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strconv"

	"github.com/rafaelb13/agentport/internal/i18n"
)

// The proxy's own pages are small, static and escaped by html/template; they
// load nothing and run no script.
var page = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title>
<style>
body{font:15px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif;margin:0;padding:48px 20px;background:#fafafa;color:#18181b}
main{max-width:640px;margin:0 auto}h1{font-size:20px;margin:0 0 8px}p{margin:0 0 16px;color:#52525b}
h2{font-size:13px;text-transform:uppercase;letter-spacing:.04em;color:#71717a;margin:24px 0 8px}
ul{list-style:none;padding:0;margin:0;border:1px solid #e4e4e7;border-radius:8px;background:#fff}
li{padding:10px 14px;border-top:1px solid #f4f4f5;display:flex;gap:12px;justify-content:space-between;flex-wrap:wrap}li:first-child{border-top:0}
a{color:#2563eb;text-decoration:none;font-family:ui-monospace,Menlo,monospace}a:hover{text-decoration:underline}
small{color:#71717a;font-family:ui-monospace,Menlo,monospace}footer{margin-top:32px;font-size:12px;color:#a1a1aa}
@media (prefers-color-scheme:dark){body{background:#09090b;color:#fafafa}p{color:#a1a1aa}ul{background:#18181b;border-color:#27272a}li{border-color:#27272a}a{color:#60a5fa}}
</style></head><body><main>
<h1>{{.Title}}</h1>
<p>{{.Lead}}</p>
{{if .Detail}}<p>{{.Detail}}</p>{{end}}
{{range .Groups}}<h2>{{.Heading}}</h2>
{{if .Links}}<ul>{{range .Links}}<li><a href="{{.URL}}">{{.Host}}</a><small>{{.Note}}</small></li>{{end}}</ul>{{else}}<p>{{.Empty}}</p>{{end}}
{{end}}
<footer>agentport</footer>
</main></body></html>
`))

type pageData struct {
	Lang   string
	Title  string
	Lead   string
	Detail string
	Groups []pageGroup
}

type pageGroup struct {
	Heading string
	Empty   string
	Links   []pageLink
}

type pageLink struct {
	URL  string
	Host string
	Note string
}

// pageLanguage picks the page language from Accept-Language, English otherwise.
func pageLanguage(r *http.Request) string {
	if language := i18n.FromAcceptLanguage(r.Header.Get("Accept-Language")); language != "" {
		return language
	}
	return i18n.English
}

func renderPage(w http.ResponseWriter, status int, data pageData) {
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = page.Execute(w, data)
}

// plainError answers a request the proxy refuses outright.
func plainError(w http.ResponseWriter, status int, message string) {
	header := w.Header()
	header.Set("Content-Type", "text/plain; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = fmt.Fprintln(w, message)
}

// link builds the address of a route as the browser reached the proxy: with
// the port of the Host header, if it had one.
func link(name, label string, port int) pageLink {
	host := name + "." + label + "." + Suffix
	authority := host
	if port != 0 && port != 80 {
		authority += ":" + strconv.Itoa(port)
	}
	return pageLink{URL: "http://" + authority + "/", Host: host}
}

// routeLinks lists a profile's routes by name.
func routeLinks(routes *profileRoutes, port int) []pageLink {
	names := make([]string, 0, len(routes.byName))
	for name := range routes.byName {
		names = append(names, name)
	}
	sort.Strings(names)
	links := make([]pageLink, 0, len(names))
	for _, name := range names {
		route := routes.byName[name]
		l := link(name, routes.label, port)
		l.Note = fmt.Sprintf(":%d → 127.0.0.1:%d", route.Remote, route.Local)
		links = append(links, l)
	}
	return links
}

// renderProfile is the 404 of a profile: the name asked for is unknown, or none
// was given, and the page lists the names that exist.
func renderProfile(w http.ResponseWriter, lang string, port int, routes *profileRoutes, asked string) {
	data := pageData{Lang: lang, Title: i18n.Tr(lang, "No address here")}
	if asked == "" {
		data.Lead = i18n.Tr(lang, "Pick one of the addresses open in %s.", routes.label+"."+Suffix)
	} else {
		data.Lead = i18n.Tr(lang, "There is no address named %s in %s.", asked, routes.label+"."+Suffix)
	}
	data.Groups = []pageGroup{{
		Heading: i18n.Tr(lang, "Open addresses"),
		Empty:   i18n.Tr(lang, "No ports are open in %s right now.", routes.label+"."+Suffix),
		Links:   routeLinks(routes, port),
	}}
	renderPage(w, http.StatusNotFound, data)
}

// renderIndex is the 404 of bare localhost and of an unknown profile: it lists
// every live profile with its names.
func (p *Proxy) renderIndex(w http.ResponseWriter, lang string, port int, askedProfile string) {
	data := pageData{Lang: lang, Title: i18n.Tr(lang, "No address here")}
	if askedProfile == "" {
		data.Lead = i18n.Tr(lang, "These are the named addresses of the ports agentport forwards to this machine.")
	} else {
		data.Lead = i18n.Tr(lang, "No running Companion uses %s.", askedProfile+"."+Suffix)
	}
	p.mu.RLock()
	now := p.opts.Now()
	labels := make([]string, 0, len(p.profiles))
	for label, routes := range p.profiles {
		if !p.expiredLocked(routes, now) {
			labels = append(labels, label)
		}
	}
	sort.Strings(labels)
	for _, label := range labels {
		routes := p.profiles[label]
		data.Groups = append(data.Groups, pageGroup{
			Heading: label + "." + Suffix,
			Empty:   i18n.Tr(lang, "No ports are open in %s right now.", label+"."+Suffix),
			Links:   routeLinks(routes, port),
		})
	}
	p.mu.RUnlock()
	if len(data.Groups) == 0 {
		data.Detail = i18n.Tr(lang, "No Companion has open ports right now.")
	}
	renderPage(w, http.StatusNotFound, data)
}

// renderClosed is the 502 of a name whose forward is gone or whose local port
// does not answer.
func renderClosed(w http.ResponseWriter, lang string, route Route) {
	renderPage(w, http.StatusBadGateway, pageData{
		Lang:   lang,
		Title:  i18n.Tr(lang, "Port closed"),
		Lead:   i18n.Tr(lang, "The port :%d is closed.", route.Remote),
		Detail: i18n.Tr(lang, "Nothing answers on 127.0.0.1:%d, the local end of this forward. Open the port again in the agentport panel, or check that its server is running.", route.Local),
	})
}

package portscan

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestMain keeps the real Scan of the smoke test away from any container
// engine on the machine running the tests: no test needs or touches Docker.
func TestMain(m *testing.M) {
	defaultNamer.containers = nil
	os.Exit(m.Run())
}

func TestDetectFramework(t *testing.T) {
	tests := []struct {
		process, cmdline, image, want string
	}{
		{"node", "node /home/dev/site/node_modules/.bin/next dev -p 3000", "", "Next.js"},
		{"next-server (v1", "next-server (v14.2.3)", "", "Next.js"},
		{"node", "node /home/dev/admin/node_modules/vite/bin/vite.js --port 5173", "", "Vite"},
		{"node", "node node_modules/.bin/nuxi dev", "", "Nuxt"},
		{"node", "remix-serve ./build/index.js", "", "Remix"},
		{"node", "node node_modules/.bin/astro dev", "", "Astro"},
		{"node", "node node_modules/.bin/storybook dev -p 6006", "", "Storybook"},
		{"node", "node node_modules/.bin/webpack serve --mode development", "", "webpack"},
		{"node", "ng serve --host 127.0.0.1", "", "Angular"},
		{"node", "ng build --watch", "", ""},
		{"uvicorn", "/home/dev/.venv/bin/python /home/dev/.venv/bin/uvicorn app.main:app --reload", "", "Uvicorn"},
		{"python3", "python3 -m uvicorn main:app", "", "Uvicorn"},
		{"python3", "/usr/bin/python3 /home/dev/.venv/bin/fastapi dev main.py", "", "FastAPI"},
		{"gunicorn", "gunicorn: master [app:app]", "", "Gunicorn"},
		{"python3", "python3 -m flask run --port 5000", "", "Flask"},
		{"python", "python manage.py runserver 0.0.0.0:8000", "", "Django"},
		{"python", "python manage.py migrate", "", ""},
		{"ruby", "ruby bin/rails server -p 3000", "", "Rails"},
		{"ruby", "puma 6.4.0 (tcp://0.0.0.0:3000) [blog]", "", "Puma"},
		{"php", "php artisan serve --port=8000", "", "Laravel"},
		{"php-fpm8.3", "php-fpm: master process (/etc/php/8.3/fpm/php-fpm.conf)", "", "PHP-FPM"},
		{"jupyter-lab", "/home/dev/.venv/bin/python -m jupyterlab --no-browser", "", "Jupyter"},
		{"python3", "python3 -m http.server 9000", "", "http.server"},
		{"ollama", "/usr/local/bin/ollama serve", "", "Ollama"},
		{"postgres", "/usr/lib/postgresql/16/bin/postgres -D /var/lib/postgresql/16/main", "", "PostgreSQL"},
		{"redis-server", "/usr/bin/redis-server 127.0.0.1:6379", "", "Redis"},
		{"mysqld", "/usr/sbin/mysqld", "", "MySQL"},
		{"mongod", "/usr/bin/mongod --config /etc/mongod.conf", "", "MongoDB"},
		{"java", "/usr/share/elasticsearch/jdk/bin/java -Xms1g org.elasticsearch.bootstrap.Elasticsearch", "", "Elasticsearch"},
		{"beam.smp", "/usr/lib/erlang/erts/bin/beam.smp -- -root /usr/lib/erlang -s rabbit boot", "", "RabbitMQ"},
		{"python3", "celery -A app flower --broker=amqp://rabbitmq//", "", ""},
		{"nginx", "nginx: master process /usr/sbin/nginx -g daemon on;", "", "nginx"},
		{"caddy", "caddy run --config /etc/caddy/Caddyfile", "", "Caddy"},
		{"beam.smp", "beam.smp -- -home /home/dev -- phx.server", "", "Phoenix"},
		// Images name the service of a container whose command line is the proxy's.
		{"", "", "postgres:16", "PostgreSQL"},
		{"", "", "docker.io/library/redis:7-alpine", "Redis"},
		{"", "", "bitnami/redis", "Redis"},
		{"", "", "ghcr.io/acme/api:1.4.2", ""},
		{"", "", "mongo@sha256:0123", "MongoDB"},
		// Nothing obvious.
		{"node", "node server.js", "", ""},
		{"python3", "python3 worker.py --queue next", "", ""},
		{"node", "node vite hmr", "", "Vite"},
		{"node", "node --inspect=9229 node_modules/.bin/next dev", "", "Next.js"},
		{"node", "npx vite --host", "", "Vite"},
		{"python3.12", "python3.12 -m gunicorn app:app", "", "Gunicorn"},
		{"node", "node /srv/app/dist/main.js --title vite", "", ""},
		{"", "", "", ""},
	}
	for _, tt := range tests {
		if got := detectFramework(tt.process, tt.cmdline, tt.image); got != tt.want {
			t.Errorf("detectFramework(%q, %q, %q) = %q, want %q", tt.process, tt.cmdline, tt.image, got, tt.want)
		}
	}
}

func TestImageRepo(t *testing.T) {
	tests := map[string]string{
		"postgres:16":                       "postgres",
		"library/postgres":                  "postgres",
		"registry.example.com:5000/a/b:1.0": "b",
		"ghcr.io/acme/api@sha256:abc":       "api",
		"Redis":                             "redis",
	}
	for in, want := range tests {
		if got := imageRepo(in); got != want {
			t.Errorf("imageRepo(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDisplayNamePriority(t *testing.T) {
	full := Listener{
		Process: "docker-proxy", Cmdline: "/usr/bin/docker-proxy -proto tcp",
		Container: "shop-db-1", ComposeProject: "shop", ComposeService: "db",
		Project: "site", Framework: "Next.js",
	}
	steps := []struct {
		drop func(*Listener)
		want string
	}{
		{func(*Listener) {}, "db (shop)"},
		{func(l *Listener) { l.ComposeProject = "" }, "db"},
		{func(l *Listener) { l.ComposeService = "" }, "shop-db-1"},
		{func(l *Listener) { l.Container = "" }, "site · Next.js"},
		{func(l *Listener) { l.Framework = "" }, "site"},
		{func(l *Listener) { l.Project, l.Framework = "", "PostgreSQL" }, "PostgreSQL"},
		{func(l *Listener) { l.Framework = "" }, "docker-proxy"},
		{func(l *Listener) { l.Process = "" }, "docker-proxy"},
		{func(l *Listener) { l.Cmdline = `C:\Tools\server.exe --port 1` }, "server.exe"},
		{func(l *Listener) { l.Cmdline = "" }, ""},
	}
	l := full
	for i, s := range steps {
		s.drop(&l)
		if got := DisplayName(l); got != s.want {
			t.Errorf("step %d: DisplayName = %q, want %q (%+v)", i, got, s.want, l)
		}
	}
}

func TestNamerNamesEveryKindOfListener(t *testing.T) {
	root := tree(t, map[string]string{
		"apps/site/package.json":       `{"name": "@acme/site"}`,
		"apps/site/.next/":             "",
		"apps/api/pyproject.toml":      "[project]\nname = \"api\"\n",
		"apps/tools/scripts/":          "",
		"apps/tools/.git/":             "",
		"elsewhere/no-markers-at-all/": "",
	})
	at := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	api := readFixture(t, "engine_api.json")
	engine := &fakeEngine{
		sockets: []string{"/var/run/docker.sock"},
		get:     func(context.Context, string) ([]byte, error) { return api, nil },
	}
	n := &namer{containers: engine.lookup(), projects: func() *projectFinder {
		f := newProjectFinder()
		f.home, f.homeParents = "/nonexistent-home", nil
		return f
	}}
	ls := []Listener{
		{Port: 3000, PID: 10, Process: "node", Cmdline: "node " + at("apps/site/node_modules/.bin/next") + " dev", Cwd: at("apps/site/.next")},
		{Port: 6379, Bind: "127.0.0.1", User: "root"},
		{Port: 7000, PID: 11, Process: "api", Cwd: "/app", ContainerID: "fedcba987654"},
		{Port: 8000, PID: 12, Process: "uvicorn", Cmdline: "/venv/bin/python /venv/bin/uvicorn app:app", Cwd: at("apps/api")},
		{Port: 8888, PID: 13, Process: "python3", Cmdline: "python3 serve.py", Cwd: at("apps/tools/scripts")},
		{Port: 9000, PID: 14, Process: "node", Cmdline: "node index.js", Cwd: at("elsewhere/no-markers-at-all")},
		{Port: 15432, Bind: "0.0.0.0", PID: 15, Process: "docker-proxy", Cmdline: "/usr/bin/docker-proxy -proto tcp -host-port 15432", Cwd: "/"},
		{Port: 5432, PID: 16, Process: "postgres", Cmdline: "/usr/lib/postgresql/16/bin/postgres -D /var/lib/postgresql/16/main", Cwd: "/var/lib/postgresql/16/main"},
		{Port: 9229, Cmdline: "/usr/local/bin/some-daemon --flag"},
	}
	n.name(context.Background(), ls)

	want := map[int]string{
		3000:  "site · Next.js",
		6379:  "cache",
		7000:  "api (acme)",
		8000:  "api · Uvicorn",
		8888:  "tools",
		9000:  "node",
		15432: "db (shop)",
		5432:  "PostgreSQL",
		9229:  "some-daemon",
	}
	for _, l := range ls {
		if l.DisplayName != want[l.Port] {
			t.Errorf(":%d DisplayName = %q, want %q (%+v)", l.Port, l.DisplayName, want[l.Port], l)
		}
	}
	site := ls[0]
	if site.Project != "site" || site.ProjectDir != at("apps/site") || site.Framework != "Next.js" {
		t.Errorf("site = %+v", site)
	}
	cache := ls[1]
	if cache.Framework != "Redis" || cache.Image != "redis:7-alpine" || cache.ContainerPort != "6379/tcp" {
		t.Errorf("cache = %+v", cache)
	}
	if hostNet := ls[2]; hostNet.Project != "" || hostNet.Container != "hostnet-api" {
		t.Errorf("the cwd of a container's process must not name a project: %+v", hostNet)
	}
	db := ls[6]
	if db.Framework != "PostgreSQL" || db.Process != "docker-proxy" || db.Cmdline == "" || db.Project != "" {
		t.Errorf("db = %+v; the raw process and command line must stay", db)
	}
	if engine.gets.Load() != 1 {
		t.Errorf("one scan asked the engine %d times", engine.gets.Load())
	}
}

func TestNamerWithoutContainersNeverAsks(t *testing.T) {
	engine := &fakeEngine{sockets: []string{"/var/run/docker.sock"}}
	n := &namer{containers: engine.lookup()}
	ls := []Listener{{Port: 3000, PID: 1, Process: "node", Cmdline: "node server.js"}}
	n.name(context.Background(), ls)
	if engine.gets.Load() != 0 || engine.runs.Load() != 0 {
		t.Error("the engine was asked although no listener looks like a container")
	}
	if ls[0].DisplayName != "node" {
		t.Errorf("DisplayName = %q", ls[0].DisplayName)
	}
}

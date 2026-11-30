package portscan

import (
	"slices"
	"strings"
)

// frameworkRule names a framework or server when a command line, a process
// name or a container image shows it. A rule matches when one of tokens (or
// a token starting with one of prefixes, or a phrase in contains) is present
// and every token of with is present too; images are matched against the
// image's repository name.
type frameworkRule struct {
	name     string
	tokens   []string
	prefixes []string
	with     []string
	contains []string
	images   []string
}

// frameworks is checked in order and the first match wins, so a tool comes
// before the runtime or server it runs on (Next.js before node, Rails before
// Puma, Laravel before php).
var frameworks = []frameworkRule{
	{name: "Next.js", tokens: []string{"next", "next-server", "next-router-worker"}},
	{name: "Nuxt", tokens: []string{"nuxt", "nuxi"}},
	{name: "Remix", tokens: []string{"remix", "remix-serve"}},
	{name: "Astro", tokens: []string{"astro"}},
	{name: "Storybook", tokens: []string{"storybook", "start-storybook"}},
	{name: "Docusaurus", tokens: []string{"docusaurus"}},
	{name: "Gatsby", tokens: []string{"gatsby"}},
	{name: "Angular", tokens: []string{"ng"}, with: []string{"serve"}},
	{name: "Create React App", tokens: []string{"react-scripts"}},
	{name: "Expo", tokens: []string{"expo"}},
	{name: "React Native", tokens: []string{"react-native"}},
	{name: "NestJS", tokens: []string{"nest"}},
	{name: "Strapi", tokens: []string{"strapi"}},
	{name: "Wrangler", tokens: []string{"wrangler"}},
	{name: "Vite", tokens: []string{"vite"}},
	{name: "webpack", tokens: []string{"webpack", "webpack-dev-server"}},
	{name: "FastAPI", tokens: []string{"fastapi"}},
	{name: "Uvicorn", tokens: []string{"uvicorn"}},
	{name: "Gunicorn", tokens: []string{"gunicorn"}},
	{name: "Hypercorn", tokens: []string{"hypercorn"}},
	{name: "Django", tokens: []string{"manage", "django-admin"}, with: []string{"runserver"}},
	{name: "Django", tokens: []string{"daphne"}},
	{name: "Flask", tokens: []string{"flask"}},
	{name: "Streamlit", tokens: []string{"streamlit"}},
	{name: "Jupyter", tokens: []string{"jupyter", "jupyter-lab", "jupyter-notebook", "jupyterlab", "jupyter-server"}, images: []string{"base-notebook", "minimal-notebook", "scipy-notebook", "datascience-notebook"}},
	{name: "MkDocs", tokens: []string{"mkdocs"}},
	{name: "http.server", tokens: []string{"http.server"}},
	{name: "Rails", tokens: []string{"rails"}},
	{name: "Puma", tokens: []string{"puma"}},
	{name: "Laravel", tokens: []string{"artisan"}, with: []string{"serve"}},
	{name: "PHP-FPM", prefixes: []string{"php-fpm"}},
	{name: "Phoenix", contains: []string{"phx.server"}},
	{name: "Hugo", tokens: []string{"hugo"}},
	{name: "Jekyll", tokens: []string{"jekyll"}},
	{name: "Ollama", tokens: []string{"ollama"}, images: []string{"ollama"}},
	{name: "PostgreSQL", tokens: []string{"postgres", "postmaster"}, images: []string{"postgres", "postgis", "timescaledb", "pgvector"}},
	{name: "Valkey", tokens: []string{"valkey-server"}, images: []string{"valkey"}},
	{name: "Redis", tokens: []string{"redis-server"}, images: []string{"redis", "redis-stack", "redis-stack-server"}},
	{name: "MariaDB", tokens: []string{"mariadbd"}, images: []string{"mariadb"}},
	{name: "MySQL", tokens: []string{"mysqld"}, images: []string{"mysql", "percona-server"}},
	{name: "MongoDB", tokens: []string{"mongod", "mongos"}, images: []string{"mongo", "mongodb-community-server"}},
	{name: "Elasticsearch", tokens: []string{"elasticsearch"}, contains: []string{"org.elasticsearch."}, images: []string{"elasticsearch"}},
	{name: "OpenSearch", tokens: []string{"opensearch"}, contains: []string{"org.opensearch."}, images: []string{"opensearch"}},
	{name: "RabbitMQ", tokens: []string{"rabbitmq-server"}, contains: []string{"rabbitmq_server", "-s rabbit "}, images: []string{"rabbitmq"}},
	{name: "Kafka", contains: []string{"kafka.Kafka"}, images: []string{"kafka", "cp-kafka"}},
	{name: "ZooKeeper", contains: []string{"org.apache.zookeeper."}, images: []string{"zookeeper", "cp-zookeeper"}},
	{name: "Tomcat", contains: []string{"org.apache.catalina."}, images: []string{"tomcat"}},
	{name: "Keycloak", contains: []string{"-Dkc.home.dir"}, images: []string{"keycloak"}},
	{name: "ClickHouse", tokens: []string{"clickhouse", "clickhouse-server"}, images: []string{"clickhouse-server", "clickhouse"}},
	{name: "Memcached", tokens: []string{"memcached"}, images: []string{"memcached"}},
	{name: "MinIO", tokens: []string{"minio"}, images: []string{"minio"}},
	{name: "Grafana", tokens: []string{"grafana", "grafana-server"}, images: []string{"grafana", "grafana-oss", "grafana-enterprise"}},
	{name: "Prometheus", tokens: []string{"prometheus"}, images: []string{"prometheus"}},
	{name: "etcd", tokens: []string{"etcd"}, images: []string{"etcd"}},
	{name: "Mailpit", tokens: []string{"mailpit"}, images: []string{"mailpit"}},
	{name: "MailHog", tokens: []string{"mailhog"}, images: []string{"mailhog"}},
	{name: "LocalStack", images: []string{"localstack"}},
	{name: "pgAdmin", images: []string{"pgadmin4"}},
	{name: "Adminer", images: []string{"adminer"}},
	{name: "code-server", tokens: []string{"code-server"}, images: []string{"code-server"}},
	{name: "Traefik", tokens: []string{"traefik"}, images: []string{"traefik"}},
	{name: "Caddy", tokens: []string{"caddy"}, images: []string{"caddy"}},
	{name: "nginx", tokens: []string{"nginx"}, images: []string{"nginx", "nginx-unprivileged", "openresty"}},
	{name: "Apache", tokens: []string{"apache2", "httpd"}, images: []string{"httpd"}},
}

// scriptExts are dropped from a command word, so "vite.js" reads "vite".
var scriptExts = []string{".js", ".mjs", ".cjs", ".ts", ".mts", ".py", ".rb", ".exe", ".cmd", ".bat", ".sh"}

// runtimes run a script named by their first argument that is not a flag.
var runtimes = []string{"node", "nodejs", "python", "ruby", "php", "deno", "bun", "perl"}

// launchers run the package named by their next argument.
var launchers = []string{"npx", "bunx", "pnpx", "exec", "dlx", "x"}

// cmdToken is one command word in lowercase: its base name, without a script
// extension or a trailing ":" (as in "nginx: master process").
func cmdToken(word string) string {
	word = strings.TrimRight(word, ":,;")
	if i := strings.LastIndexAny(word, `/\`); i >= 0 {
		word = word[i+1:]
	}
	word = strings.ToLower(word)
	for _, ext := range scriptExts {
		if trimmed, ok := strings.CutSuffix(word, ext); ok && trimmed != "" {
			return trimmed
		}
	}
	return word
}

// cmdTokens reads the process name and the command line. commands are the
// words that name what runs: the process name, the executable, any word that
// is a path, the module after "-m", the script after a runtime (node,
// python...) and the package after npx. all holds every word, for the
// arguments a rule needs besides (such as "runserver").
func cmdTokens(process, cmdline string) (commands, all map[string]bool) {
	commands, all = map[string]bool{}, map[string]bool{}
	for _, w := range strings.Fields(process) {
		if t := cmdToken(w); t != "" {
			commands[t], all[t] = true, true
		}
	}
	words := strings.Fields(cmdline)
	if len(words) > 64 {
		words = words[:64]
	}
	wantNext := false // the next word that is not a flag names what runs
	for i, w := range words {
		t := cmdToken(w)
		if t == "" {
			continue
		}
		all[t] = true
		flag := strings.HasPrefix(w, "-")
		switch {
		case i == 0, !flag && (wantNext || strings.ContainsAny(w, `/\`)):
			commands[t] = true
			wantNext = false
		case w == "-m":
			wantNext = true
		}
		if i == 0 || (!flag && commands[t]) {
			base := strings.TrimRight(t, "0123456789.")
			if slices.Contains(runtimes, base) || slices.Contains(launchers, t) {
				wantNext = true
			}
		}
	}
	return commands, all
}

// imageRepo is the repository name of an image reference, without registry,
// namespace, tag or digest: "ghcr.io/acme/postgres:16@sha256:..." gives "postgres".
func imageRepo(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if i := strings.LastIndexByte(image, '/'); i >= 0 {
		image = image[i+1:]
	}
	image, _, _ = strings.Cut(image, ":")
	return strings.ToLower(image)
}

// detectFramework names the framework or server behind a listener from its
// process name and command line, or from its container image. It returns ""
// when nothing obvious shows.
func detectFramework(process, cmdline, image string) string {
	commands, all := cmdTokens(process, cmdline)
	repo := ""
	if image != "" {
		repo = imageRepo(image)
	}
	for _, r := range frameworks {
		if r.matchCmd(commands, all, cmdline) {
			return r.name
		}
		for _, img := range r.images {
			if repo == img {
				return r.name
			}
		}
	}
	return ""
}

func (r frameworkRule) matchCmd(commands, all map[string]bool, cmdline string) bool {
	hit := false
	for _, t := range r.tokens {
		if commands[t] {
			hit = true
			break
		}
	}
	if !hit {
		for _, p := range r.prefixes {
			for t := range commands {
				if strings.HasPrefix(t, p) {
					hit = true
					break
				}
			}
		}
	}
	if !hit {
		for _, c := range r.contains {
			if strings.Contains(cmdline, c) {
				hit = true
				break
			}
		}
	}
	if !hit {
		return false
	}
	for _, w := range r.with {
		if !all[w] {
			return false
		}
	}
	return true
}

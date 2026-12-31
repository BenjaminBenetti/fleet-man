package appview

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestRecognitionTraps(t *testing.T) {
	for _, x := range []struct{ name, image, argv, env, ports, procs, product, kind, runtime string }{
		{"python app, POSTGRES_*", "acme/api", "python|/app.py", "POSTGRES_HOST POSTGRES_USER PGHOST PYTHON_VERSION", "", "", "", "service", "python"},
		{"client-only image name", "acme/postgres-client:1", "/sync.sh", "", "", "", "", "service", ""},
		{"psql job on postgres", "postgres:17", "docker-entrypoint.sh|bash|-c|pg_dump -h db app | gzip > /b/x.gz", "PG_VERSION PGDATA", "5432", "", "postgresql", "job", ""},
		{"redis-cli ping", "redis:7", "docker-entrypoint.sh|sh|-c|until redis-cli -h redis ping; do sleep 1; done", "REDIS_VERSION", "6379", "", "redis", "job", ""},
		{"alpine installs psql", "alpine", "sh|-c|apk add postgresql-client && psql -h db -f x.sql", "", "", "", "postgresql", "job", ""},
		{"migrate then node", "acme/web", "docker-entrypoint.sh|sh|-c|npx prisma migrate deploy && node server.js", "NODE_VERSION", "", "", "", "service", "nodejs"},
		{"psql then node", "acme/web", "sh|-c|until psql -c 'select 1'; do sleep 1; done; exec node server.js", "NODE_VERSION", "", "", "", "service", "nodejs"},
		{"wait-for-it", "acme/web", "./wait-for-it.sh|db:5432|-t|30|--|gunicorn|app:app", "", "", "", "", "service", "python"},
		{"local build named vault", "vault", "docker-entrypoint.sh|node|server.js", "NODE_VERSION", "", "", "", "service", "nodejs"},
		{"company image named vault", "registry.acme.io/team/vault:2", "/vault-api", "", "", "", "", "service", ""},
		{"company image named vector", "acme/vector", "/app", "", "", "", "", "service", ""},
		{"compose-built from postgres", "shop-db", "docker-entrypoint.sh|postgres", "PG_VERSION PGDATA", "5432", "", "postgresql", "database", ""},
		{"go app, user set PG_VERSION", "acme/orders", "/orders", "PG_VERSION", "8080", "/orders", "", "service", ""},
		{"backup on mysql base", "acme/mysql-backup", "/backup.sh", "MYSQL_VERSION", "3306", "/bin/sh /backup.sh;sleep 3600", "", "service", ""},
		{"digest ref", "docker.io/library/postgres:17@sha256:abc", "docker-entrypoint.sh|postgres", "", "", "", "postgresql", "database", ""},
		{"image is an id", "sha256:0123", "docker-entrypoint.sh|redis-server", "REDIS_VERSION", "", "", "redis", "cache", ""},
		{"host with port, no tag", "localhost:5000/postgres", "docker-entrypoint.sh|postgres", "", "", "", "postgresql", "database", ""},
		{"supervisord", "acme/mono", "/usr/bin/supervisord|-c|/etc/s.conf", "NGINX_VERSION", "80", "", "", "service", ""},
		{"nginx custom name", "acme/edge", "/docker-entrypoint.sh|nginx|-g|daemon off;", "NGINX_VERSION", "80", "", "", "service", "nginx"},
		{"nginx own registry", "reg.acme.io/base/nginx", "/docker-entrypoint.sh|nginx|-g|daemon off;", "", "80", "", "nginx", "web", ""},
		{"java app on 5432", "acme/x", "java|-jar|/app.jar", "JAVA_HOME", "5432", "", "", "service", "java"},
		{"dotnet", "acme/y", "dotnet|Shop.dll", "", "", "", "", "service", "dotnet"},
		{"otel-wrapped python", "acme/z", "opentelemetry-instrument|--traces_exporter|otlp|uvicorn|main:app", "", "", "", "", "service", "python"},
		{"apache/kafka derived", "acme/bus", "/__cacert_entrypoint.sh|/etc/kafka/docker/run", "", "", "", "kafka", "queue", ""},
		{"redis with sh start script denied", "redis:7", "docker-entrypoint.sh|/seed.sh", "REDIS_VERSION", "", "/bin/sh /seed.sh", "redis", "job", ""},
		{"supabase name", "supabase/postgres:17", "docker-entrypoint.sh|postgres|-D|/etc/postgresql", "", "", "", "supabase-postgres", "database", ""},
		{"sentinel", "redis:7", "docker-entrypoint.sh|redis-sentinel|/s.conf", "", "", "", "redis", "cache", ""},
		{"gosu", "acme/q", "gosu|app|python3.12|-m|app", "", "", "", "", "service", "python"},
		{"env A=b node", "acme/q", "env|A=b|node|x.js", "", "", "", "", "service", "nodejs"},
		{"bitnami exporter", "bitnami/postgres-exporter", "/opt/bitnami/postgres-exporter/bin/postgres_exporter", "", "", "", "exporter", "observability", ""},
		{"kube-state-metrics", "registry.k8s.io/kube-state-metrics/kube-state-metrics:v2", "", "", "", "", "", "service", ""},
		{"conflicting repository", "postgres", "redis-server", "", "", "", "redis", "cache", ""},
		{"own script on redis", "redis:7", "python|cache.py", "REDIS_VERSION", "6379", "", "", "service", "python"},
		{"inherited server", "example/data", "/start.sh", "PG_VERSION", "", "/bin/sh /start.sh;/usr/bin/postgres -D /db", "postgresql", "database", ""},
		{"environment alone", "example/data", "/app", "BITNAMI_APP_NAME PG_VERSION PGDATA", "5432", "", "", "service", ""},
		{"bitnami program", "example/data", "/opt/bitnami/scripts/redis/entrypoint.sh|/opt/bitnami/scripts/redis/run.sh", "", "", "", "redis", "cache", ""},
		{"misleading program argument", "example/web", "node|/etc/kafka/docker/run", "", "", "", "", "service", "nodejs"},
		{"misleading flag", "example/web", "app|--config=/opt/bitnami/scripts/redis/run.sh", "", "", "", "", "service", ""},
		{"wrapper user is postgres", "example/x", "gosu|postgres|redis-server", "", "", "", "redis", "cache", ""},
		{"flags-only override", "postgres", "docker-entrypoint.sh|-c|max_connections=50", "", "", "", "postgresql", "database", ""},
		{"quoted data", "example/x", `sh|-c|echo "not a command; postgres"; exec python service.py`, "", "", "", "", "service", "python"},
		{"comment", "example/x", "sh|-c|# skip; postgres\nnode service.js", "", "", "", "", "service", "nodejs"},
		{"no label from ports", "example/x", "", "", "80 3306 5432 6379", "", "", "service", ""},
		{"wildcard repository", "registry:5000/zalando/spilo-17:4", "postgres", "", "", "", "postgresql", "database", ""},
		{"admin", "dpage/pgadmin4", "", "", "", "", "pgadmin", "admin", ""},
		{"known interpreter", "adminer:latest", "php|-S|[::]:8080", "", "", "", "adminer", "admin", ""},
		{"unexpected interpreter", "adminer:latest", "node|server.js", "", "", "", "", "service", "nodejs"},
		{"rabbit on erlang", "example/bus", "/start.sh", "RABBITMQ_VERSION", "", "beam.smp -pa /usr/lib/rabbitmq/lib", "rabbitmq", "queue", ""},
	} {
		t.Run(x.name, func(t *testing.T) {
			f := Facts{Image: x.image, Env: map[string]bool{}}
			if x.argv != "" {
				f.Argv = strings.Split(x.argv, "|")
				if strings.Contains(x.argv, "|-c|") {
					i := slices.Index(f.Argv, "-c") + 1
					f.Argv = append(f.Argv[:i], strings.Join(f.Argv[i:], "|"))
				}
			}
			for _, e := range strings.Fields(x.env) {
				f.Env[e] = true
			}
			for _, port := range strings.Fields(x.ports) {
				n, err := strconv.Atoi(port)
				if err != nil {
					t.Fatal(err)
				}
				f.Ports = append(f.Ports, n)
			}
			r := identify(f)
			if x.procs != "" {
				if !r.NeedTop {
					t.Fatal("expected a process check")
				}
				for _, p := range strings.Split(x.procs, ";") {
					f.Procs = append(f.Procs, strings.Fields(p))
				}
				r = identify(f)
			}
			if r.Product != x.product || r.Kind != x.kind || r.Runtime != x.runtime {
				t.Errorf("got %q/%q/%q want %q/%q/%q", r.Product, r.Kind, r.Runtime, x.product, x.kind, x.runtime)
			}
		})
	}
}

func TestKubernetesRecognition(t *testing.T) {
	f := Facts{Kube: true, AppLabel: "redis"}
	if got := identify(f); got.Product != "" || got.NeedTop {
		t.Fatalf("label alone: %+v", got)
	}
	f.Ports = []int{6379}
	if got := identify(f); got.Product != "redis" {
		t.Fatalf("label and port: %+v", got)
	}
	f.Image = "oliver006/redis_exporter"
	if got := identify(f); got.Product != "exporter" {
		t.Fatalf("exporter sidecar: %+v", got)
	}
}

func TestCatalogue(t *testing.T) {
	validKinds := []string{"service", "worker", "job", "web", "proxy", "database", "cache", "queue", "search", "storage", "observability", "collector", "identity", "mail", "admin"}
	seen := map[string]bool{}
	for _, p := range products().Products {
		if seen[p.ID] || p.ID == "" || !slices.Contains(validKinds, p.Kind) {
			t.Errorf("invalid catalogue entry %q (%s)", p.ID, p.Kind)
		}
		seen[p.ID] = true
		for _, repo := range p.Repos {
			ref := "test.registry/" + strings.ReplaceAll(repo, "*", "test") + ":1@sha256:abc"
			if got := identify(Facts{Image: ref}); got.Product != p.ID || got.Kind != p.Kind {
				t.Errorf("%s: got %+v, want %s/%s", ref, got, p.ID, p.Kind)
			}
		}
	}
	if len(seen) < 130 {
		t.Errorf("only %d products", len(seen))
	}
}

func TestApplicationCorrections(t *testing.T) {
	for _, choice := range [][2]string{
		{"", ""}, {"worker", ""}, {"job", ""}, {"admin", ""}, {"database", "postgresql"}, {"cache", "redis"}, {"proxy", "caddy"}, {"proxy", "nginx"}, {"web", "httpd"}, {"collector", "opentelemetry"}, {"observability", "jaeger"},
	} {
		if !ValidCorrection(choice[0], choice[1]) {
			t.Error(choice)
		}
	}
	for _, p := range products().Products {
		if !ValidCorrection(p.Kind, p.ID) {
			t.Errorf("catalogue product rejected: %s %s", p.Kind, p.ID)
		}
	}
	for _, bad := range [][2]string{{"", "nginx"}, {"database", "nginx"}, {"custom", ""}, {"worker", "something unknown"}, {"process", ""}} {
		if ValidCorrection(bad[0], bad[1]) {
			t.Error(bad)
		}
	}
}

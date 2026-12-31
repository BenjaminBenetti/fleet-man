// The names and marks of the products the daemon can recognise. A product that is
// not listed here (an older GUI, a newer daemon) is shown by its id and its letters.
import { BRANDS, FILLED } from "./brands";

const NAMES: Record<string, string> = {
  docker: "Docker", elastic: "Elastic", postgresql: "PostgreSQL", timescaledb: "TimescaleDB", postgis: "PostGIS", pgvector: "PostgreSQL + pgvector", "supabase-postgres": "Supabase Postgres", citus: "Citus",
  paradedb: "ParadeDB", pgbouncer: "PgBouncer", mysql: "MySQL", mariadb: "MariaDB", sqlserver: "SQL Server", oracle: "Oracle Database",
  mongodb: "MongoDB", cassandra: "Cassandra", scylladb: "ScyllaDB", clickhouse: "ClickHouse", cockroachdb: "CockroachDB", yugabytedb: "YugabyteDB",
  couchdb: "CouchDB", couchbase: "Couchbase", neo4j: "Neo4j", influxdb: "InfluxDB", surrealdb: "SurrealDB", qdrant: "Qdrant",
  weaviate: "Weaviate", milvus: "Milvus", chroma: "Chroma", redis: "Redis", valkey: "Valkey", dragonfly: "Dragonfly",
  keydb: "KeyDB", memcached: "Memcached", kafka: "Kafka", redpanda: "Redpanda", rabbitmq: "RabbitMQ", nats: "NATS",
  pulsar: "Apache Pulsar", activemq: "ActiveMQ", mosquitto: "Mosquitto", emqx: "EMQX (MQTT)", nsq: "NSQ", elasticmq: "ElasticMQ (SQS)",
  zookeeper: "ZooKeeper", etcd: "etcd", consul: "Consul", temporal: "Temporal", nginx: "nginx", httpd: "Apache httpd",
  caddy: "Caddy", traefik: "Traefik", haproxy: "HAProxy", envoy: "Envoy", "nginx-proxy": "nginx proxy", kong: "Kong",
  apisix: "APISIX", varnish: "Varnish", elasticsearch: "Elasticsearch", opensearch: "OpenSearch", meilisearch: "Meilisearch", typesense: "Typesense",
  solr: "Apache Solr", minio: "MinIO", rustfs: "RustFS", seaweedfs: "SeaweedFS", garage: "Garage", prometheus: "Prometheus",
  alertmanager: "Alertmanager", grafana: "Grafana", loki: "Grafana Loki", tempo: "Grafana Tempo", mimir: "Grafana Mimir", "otel-lgtm": "Grafana LGTM",
  jaeger: "Jaeger", zipkin: "Zipkin", "otel-collector": "OpenTelemetry Collector", alloy: "Grafana Alloy", "fluent-bit": "Fluent Bit", vector: "Vector",
  victoriametrics: "VictoriaMetrics", sentry: "Sentry", signoz: "SigNoz", exporter: "Metrics exporter", keycloak: "Keycloak", dex: "Dex",
  authentik: "authentik", ory: "Ory", zitadel: "ZITADEL", "oauth2-proxy": "OAuth2 Proxy", openldap: "OpenLDAP", "supabase-auth": "Supabase Auth",
  vault: "Vault", openbao: "OpenBao", mailpit: "Mailpit", mailhog: "MailHog", maildev: "MailDev", smtp4dev: "smtp4dev",
  localstack: "LocalStack (AWS)", moto: "Moto (AWS)", "dynamodb-local": "DynamoDB Local", azurite: "Azurite (Azure Storage)", "cosmos-emulator": "Cosmos DB emulator", "servicebus-emulator": "Service Bus emulator",
  "gcloud-emulators": "Google Cloud emulator", "fake-gcs": "fake-gcs-server", wiremock: "WireMock", mockserver: "MockServer", pgadmin: "pgAdmin", adminer: "Adminer",
  phpmyadmin: "phpMyAdmin", "mongo-express": "mongo-express", "redis-commander": "Redis Commander", redisinsight: "Redis Insight", "kafka-ui": "Kafka UI", "redpanda-console": "Redpanda Console",
  kibana: "Kibana", "temporal-ui": "Temporal UI", "supabase-studio": "Supabase Studio", portainer: "Portainer", postgrest: "PostgREST", hasura: "Hasura",
  "schema-registry": "Schema Registry", ollama: "Ollama", vllm: "vLLM", n8n: "n8n", registry: "Container registry", flyway: "Flyway",
  liquibase: "Liquibase", "golang-migrate": "migrate", "minio-mc": "MinIO client", "aws-cli": "AWS CLI", nodejs: "Node.js", bun: "Bun",
  deno: "Deno", python: "Python", java: "Java", dotnet: ".NET", ruby: "Ruby", php: "PHP",
  elixir: "Elixir", rust: "Rust", go: "Go", node: "Node.js", opentelemetry: "OpenTelemetry", apache: "Apache httpd",
};
const MARKS: Record<string, string> = {
  postgresql: "postgresql", timescaledb: "timescale", postgis: "postgresql", pgvector: "postgresql", "supabase-postgres": "supabase", citus: "postgresql", paradedb: "postgresql", mariadb: "mariadb",
  mongodb: "mongodb", cassandra: "apachecassandra", scylladb: "scylladb", clickhouse: "clickhouse", cockroachdb: "cockroachlabs", couchdb: "apachecouchdb",
  couchbase: "couchbase", neo4j: "neo4j", influxdb: "influxdb", surrealdb: "surrealdb", qdrant: "qdrant",
  milvus: "milvus", redis: "redis", kafka: "apachekafka", rabbitmq: "rabbitmq", nats: "natsdotio", pulsar: "apachepulsar", mosquitto: "eclipsemosquitto", etcd: "etcd",
  consul: "consul", temporal: "temporal", "temporal-ui": "temporal", nginx: "nginx", "nginx-proxy": "nginx", httpd: "apache", apache: "apache", caddy: "caddy",
  traefik: "traefikproxy", haproxy: "haproxy", envoy: "envoyproxy", kong: "kong", opensearch: "opensearch", meilisearch: "meilisearch", solr: "apachesolr", minio: "minio",
  rustfs: "rustfs", prometheus: "prometheus", alertmanager: "prometheus", grafana: "grafana", loki: "grafana", tempo: "grafana", mimir: "grafana", "otel-lgtm": "grafana", alloy: "grafana",
  jaeger: "jaeger", "otel-collector": "opentelemetry", opentelemetry: "opentelemetry", "fluent-bit": "fluentbit", victoriametrics: "victoriametrics", sentry: "sentry",
  keycloak: "keycloak", authentik: "authentik", ory: "ory", vault: "vault", openbao: "openbao", "gcloud-emulators": "googlecloud",
  adminer: "adminer", phpmyadmin: "phpmyadmin", portainer: "portainer", "supabase-studio": "supabase", "supabase-auth": "supabase", hasura: "hasura",
  ollama: "ollama", vllm: "vllm", n8n: "n8n", flyway: "flyway", liquibase: "liquibase", "minio-mc": "minio",
  node: "nodedotjs", nodejs: "nodedotjs", bun: "bun", deno: "deno", python: "python", java: "openjdk", dotnet: "dotnet", ruby: "ruby",
  php: "php", elixir: "elixir", rust: "rust", go: "go",
};

const own = <T>(table: Record<string, T>, key: string): T | undefined => (Object.hasOwn(table, key) ? table[key] : undefined);
export const nameOf = (id: string): string => own(NAMES, id) ?? id.charAt(0).toUpperCase() + id.slice(1);
/** A 24x24 path in one colour, when the product has a mark that may be shown. */
export function markOf(id: string | undefined): string | undefined {
  const mark = id === undefined ? undefined : own(MARKS, id);
  return mark === undefined ? undefined : own(FILLED, mark) ?? own(BRANDS, mark);
}

/** Products without a licensed glyph use a short name on their own shape. */
export function tileOf(id: string): string {
  switch (id) {
    case "mysql": return "My";
    case "docker": return "Do";
    case "elasticsearch": return "ES";
    case "elastic": return "El";
    default: return letters(nameOf(id));
  }
}

/** Two letters for what has no mark: "ledger-db" is LD, "admin" is Ad. */
export function letters(name: string): string {
  const words = name.split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  if (!words.length) return "?";
  return words.length > 1 ? (words[0]![0]! + words[1]![0]!).toUpperCase() : words[0]!.charAt(0).toUpperCase() + words[0]!.slice(1, 2);
}

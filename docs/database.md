# A database

```sh
git apply docs/database.md
go get github.com/jackc/pgx/v5@v5.14.1 && go mod tidy
```

This adds PostgreSQL to the app: the address from `DATABASE_URL` (or the file `DATABASE_URL_FILE` names), a
bounded pool that is closed after the last request, and `app migrate`, which a hook runs before the pods of a
release start. The platform makes the database because of `database: {postgres: {}}`.

`db` is a `pgxpool.Pool`: pass it to `newHandler` and on to the routes. Give every query the context of its request, so that it ends with it. Never log its address.
A migration only adds: during a canary, and after a rollback, the version before runs on the new schema.
`/healthz` and `/readyz` do not ask the database: when it is away, requests have to fail as counted 5xx.

Written for the template as it was; when the app has changed, read the diff instead. It passed
`mise run conformance`, which starts a PostgreSQL of the platform's version and runs the hook twice.

```diff
diff --git a/.dockerignore b/.dockerignore
index 466dcb0..51143db 100644
--- a/.dockerignore
+++ b/.dockerignore
@@ -3,4 +3,5 @@
 !go.mod
 !go.sum
 !*.go
+!migrations
 *_test.go
diff --git a/Containerfile b/Containerfile
index 72c5edb..9df4401 100644
--- a/Containerfile
+++ b/Containerfile
@@ -13,6 +13,7 @@ COPY go.mod go.sum ./
 RUN go mod download
 # Only what the build needs; add a COPY here (and to .dockerignore) for files embedded at build time.
 COPY *.go ./
+COPY migrations ./migrations
 RUN --network=none --mount=type=cache,target=/root/.cache/go-build \
     go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o /out/app .
 # The licences of what is compiled in ask for their text to go with the binary.
diff --git a/config.go b/config.go
index 9cd0fb3..bb4ea03 100644
--- a/config.go
+++ b/config.go
@@ -17,6 +17,8 @@ type config struct {
 	port        uint16
 	metricsPort uint16
 	logLevel    slog.Level
+	// Address and password of the database; the platform sets it. Never logged.
+	databaseURL string
 	// How long to keep serving after SIGTERM with /readyz failing, so that the endpoint is removed from
 	// the Service before connections are refused.
 	shutdownDelay time.Duration
@@ -33,13 +35,14 @@ func readConfig(get lookup) (config, error) {
 	level, levelErr := parsed(get, "LOG_LEVEL", parseLevel)
 	delay, delayErr := parsed(get, "SHUTDOWN_DELAY_SECS", parseSeconds)
 	timeout, timeoutErr := parsed(get, "REQUEST_TIMEOUT_SECS", parseSeconds)
-	if err := errors.Join(portErr, metricsErr, levelErr, delayErr, timeoutErr); err != nil {
+	databaseURL, databaseErr := setting(get, "DATABASE_URL")
+	if err := errors.Join(portErr, metricsErr, levelErr, delayErr, timeoutErr, databaseErr); err != nil {
 		return config{}, err
 	}
 	if port == metricsPort {
 		return config{}, fmt.Errorf("PORT and METRICS_PORT are both %d: the two listeners need different ports", port)
 	}
-	return config{port: port, metricsPort: metricsPort, logLevel: level, shutdownDelay: delay, requestTimeout: timeout}, nil
+	return config{port: port, metricsPort: metricsPort, logLevel: level, databaseURL: databaseURL, shutdownDelay: delay, requestTimeout: timeout}, nil
 }
 
 // setting returns the value of a variable, or the content of the file that <name>_FILE names. Use the
diff --git a/config_test.go b/config_test.go
index d1789d1..aff6308 100644
--- a/config_test.go
+++ b/config_test.go
@@ -15,6 +15,7 @@ func complete() map[string]string {
 		"PORT":                 "8080",
 		"METRICS_PORT":         "9090",
 		"LOG_LEVEL":            "warn",
+		"DATABASE_URL":         "postgresql://localhost/app",
 		"SHUTDOWN_DELAY_SECS":  "2",
 		"REQUEST_TIMEOUT_SECS": "20",
 	}
@@ -28,7 +29,7 @@ func from(variables map[string]string) lookup {
 }
 
 func TestConfigComplete(t *testing.T) {
-	want := config{port: 8080, metricsPort: 9090, logLevel: slog.LevelWarn, shutdownDelay: 2 * time.Second, requestTimeout: 20 * time.Second}
+	want := config{port: 8080, metricsPort: 9090, logLevel: slog.LevelWarn, databaseURL: "postgresql://localhost/app", shutdownDelay: 2 * time.Second, requestTimeout: 20 * time.Second}
 	got, err := readConfig(from(complete()))
 	if err != nil || got != want {
 		t.Fatalf("got %+v, %v; want %+v", got, err, want)
diff --git a/deploy/values.yaml b/deploy/values.yaml
index e516eac..10c63b1 100644
--- a/deploy/values.yaml
+++ b/deploy/values.yaml
@@ -1,5 +1,35 @@
 # Values of charts/app (bnidp/platform). The platform provides the image (tag and digest), the host and the
 # platform labels: they are not set here.
+database:
+  postgres: {}
+
+hooks:
+  # Before the pods of a release: a migration that fails stops it.
+  migrate:
+    when: before
+    backoffLimit: 2
+    activeDeadlineSeconds: 120
+    containers:
+      migrate:
+        args: [migrate]
+        env: &env
+          PORT:
+            value: "8080"
+          METRICS_PORT:
+            value: "9090"
+          LOG_LEVEL:
+            value: info
+          SHUTDOWN_DELAY_SECS:
+            value: "5"
+          REQUEST_TIMEOUT_SECS:
+            value: "20"
+        resources: &resources
+          requests:
+            cpu: 25m
+            memory: 32Mi
+          limits:
+            memory: 64Mi
+
 containers:
   app:
     ports:
@@ -7,18 +37,7 @@ containers:
         port: 8080
       metrics:
         port: 9090
-    env:
-      PORT:
-        value: "8080"
-      METRICS_PORT:
-        value: "9090"
-      LOG_LEVEL:
-        value: info
-      SHUTDOWN_DELAY_SECS:
-        value: "5"
-      # With the delay above it has to fit in terminationGracePeriodSeconds, 30 unless set.
-      REQUEST_TIMEOUT_SECS:
-        value: "20"
+    env: *env
     healthChecks:
       liveness:
         httpGet:
@@ -31,12 +50,7 @@ containers:
           port: http
         periodSeconds: 5
     # Requests and a memory limit, no CPU limit.
-    resources:
-      requests:
-        cpu: 25m
-        memory: 32Mi
-      limits:
-        memory: 64Mi
+    resources: *resources
     securityContext:
       runAsNonRoot: true
       readOnlyRootFilesystem: true
diff --git a/main.go b/main.go
index 9bfb2e0..497c9c9 100644
--- a/main.go
+++ b/main.go
@@ -10,6 +10,7 @@ import (
 	"net/http"
 	"os"
 	"os/signal"
+	"slices"
 	"strconv"
 	"sync/atomic"
 	"syscall"
@@ -36,8 +37,9 @@ func main() {
 }
 
 func run(args []string) error {
-	if len(args) > 0 {
-		return fmt.Errorf("unknown arguments %q", args)
+	migrating := slices.Equal(args, []string{"migrate"})
+	if len(args) > 0 && !migrating {
+		return fmt.Errorf("unknown arguments %q; usage: app [migrate]", args)
 	}
 	cfg, err := readConfig(os.LookupEnv)
 	if err != nil {
@@ -50,6 +52,15 @@ func run(args []string) error {
 	stop, forget := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
 	defer forget()
 
+	db, err := connect(stop, cfg.databaseURL)
+	if err != nil {
+		return err
+	}
+	defer db.Close() // after serve: no request is open any more
+	if migrating {
+		return migrate(stop, db)
+	}
+
 	var ready atomic.Bool
 	ready.Store(true)
 	m := newMetrics()
diff --git a/migrations/0001_greetings.sql b/migrations/0001_greetings.sql
new file mode 100644
index 0000000..1a09209
--- /dev/null
+++ b/migrations/0001_greetings.sql
@@ -0,0 +1,5 @@
+CREATE TABLE greetings (
+    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
+    name       text        NOT NULL,
+    created_at timestamptz NOT NULL DEFAULT now()
+);
diff --git a/store.go b/store.go
new file mode 100644
index 0000000..2d405a2
--- /dev/null
+++ b/store.go
@@ -0,0 +1,76 @@
+package main
+
+import (
+	"context"
+	"embed"
+	"errors"
+	"fmt"
+	"io/fs"
+	"time"
+
+	"github.com/jackc/pgx/v5"
+	"github.com/jackc/pgx/v5/pgxpool"
+)
+
+//go:embed migrations/*.sql
+var migrations embed.FS
+
+// connect fails when the database does not answer, so that a version that cannot reach it never gets ready.
+func connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
+	cfg, err := pgxpool.ParseConfig(url)
+	if err != nil {
+		return nil, errors.New("DATABASE_URL is not the address of a database") // err could quote the password
+	}
+	// Of one pod. Postgres takes 100, and a canary doubles the pods.
+	cfg.MaxConns = 5
+	// A connection is not kept for ever: the database can move behind its name.
+	cfg.MaxConnLifetime = 30 * time.Minute
+	cfg.MaxConnLifetimeJitter = 5 * time.Minute
+	cfg.MaxConnIdleTime = 5 * time.Minute
+	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
+	db, err := pgxpool.NewWithConfig(ctx, cfg)
+	if err != nil {
+		return nil, fmt.Errorf("make the pool: %w", err)
+	}
+	if err := db.Ping(ctx); err != nil {
+		db.Close()
+		return nil, fmt.Errorf("reach the database: %w", err)
+	}
+	return db, nil
+}
+
+// migrate applies the files of migrations/ that the database does not have yet, by name. During a canary
+// and after a rollback the version before runs on the new schema: a migration only adds. What nothing uses
+// any more goes in a later release.
+func migrate(ctx context.Context, db *pgxpool.Pool) error {
+	files, err := fs.Glob(migrations, "migrations/*.sql")
+	if err != nil {
+		return err
+	}
+	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
+		// One at a time; the lock ends with the transaction.
+		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1)"); err != nil {
+			return err
+		}
+		if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())"); err != nil {
+			return err
+		}
+		for _, file := range files {
+			added, err := tx.Exec(ctx, "INSERT INTO migrations (name) VALUES ($1) ON CONFLICT DO NOTHING", file)
+			if err != nil {
+				return err
+			}
+			if added.RowsAffected() == 0 {
+				continue
+			}
+			sql, err := migrations.ReadFile(file)
+			if err != nil {
+				return err
+			}
+			if _, err := tx.Exec(ctx, string(sql)); err != nil {
+				return fmt.Errorf("%s: %w", file, err)
+			}
+		}
+		return nil
+	})
+}
```

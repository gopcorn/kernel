MODPATH ?= github.com/gopcorn/kernel
MODULES := $(shell go list -m -f '{{.Dir}}')

.PHONY: init vet build test isolation dev-up dev-down dev-env verify-pins hooks

init:
	@rm -f go.work go.work.sum
	go work init 
	go work use -r .
	@echo "go.work created:" && go list -m

vet:
	@for m in $(MODULES); do (cd $$m && go vet ./...) || exit 1; done

# Each library module must build with the released versions of the others (no go.work).
verify-pins:
	scripts/verify-pins.sh

# Run verify-pins before every git push.
hooks:
	git config core.hooksPath scripts/hooks
	@echo "pre-push hook installed (skip once with git push --no-verify)"

build:
	GOWORK=off go build ./...

test:
	@for m in $(MODULES); do echo "== $$m"; (cd $$m && go test -race ./...) || exit 1; done

# Rule 1: sdk imports nothing else from this repository
# The kernel builds with any set of batteries left out (kernelctl build --without ...).
lean:
	cd cmd/kernel && go vet -tags without_mongodb,without_sqlite,without_kafka,without_rabbitmq,without_nats,without_streams,without_temporal,without_otel . \
	  && go build -tags without_mongodb,without_sqlite,without_kafka,without_rabbitmq,without_nats,without_streams,without_temporal,without_otel -o /dev/null .

# Rule 2: kernel only imports sdk (and itself)
isolation:
	@bad=$$(cd sdk && go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./... \
	  | grep '^$(MODPATH)/' | grep -Ev '^$(MODPATH)/sdk(/|$$)' || true); \
	[ -z "$$bad" ] || { echo "sdk imports other repo packages:"; echo "$$bad"; exit 1; }
	@bad=$$(cd kernel && go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./... \
	  | grep '^$(MODPATH)/' | grep -Ev '^$(MODPATH)/(sdk|kernel)(/|$$)' || true); \
	[ -z "$$bad" ] || { echo "kernel imports forbidden repo packages:"; echo "$$bad"; exit 1; }
	@echo "isolation ok"

# A local stack: Postgres and Valkey, plus any compose profiles in PROFILES
# (kafka rabbitmq nats mariadb mongo). See docker-compose.yml.
PROFILES ?=
dev-up:
	docker compose $(foreach p,$(PROFILES),--profile $(p)) up -d --wait
	@$(MAKE) --no-print-directory dev-env PROFILES="$(PROFILES)"

dev-down:
	docker compose --profile kafka --profile rabbitmq --profile nats --profile mariadb --profile mongo --profile temporal --profile prometheus down -v

# The environment variables that point the kernel binary at the dev stack.
dev-env:
	@echo "export DATABASE_URL='postgres://postgres:dev@127.0.0.1:5432/postgres?sslmode=disable'"
	@echo "export VALKEY_URL='valkey://127.0.0.1:6379'"
	@echo "# Admin tokens: copy deploy/admin-tokens.example.json, put in your own tokens, then"
	@echo "export KERNEL_ADMIN_TOKENS_FILE='/path/to/admin-tokens.json'"
	@for p in $(PROFILES); do case $$p in \
	  kafka)    echo "export KAFKA_BROKERS='127.0.0.1:9092'" ;; \
	  rabbitmq) echo "export RABBITMQ_URL='amqp://guest:guest@127.0.0.1:5672/'" ;; \
	  nats)     echo "export NATS_URL='nats://127.0.0.1:4222'" ;; \
	  mariadb)  echo "# MariaDB instead of Postgres: unset DATABASE_URL, then"; echo "export MARIADB_DSN='root:dev@tcp(127.0.0.1:3306)/'" ;; \
	  temporal) echo "export TEMPORAL_ENABLED=true"; echo "export TEMPORAL_ADDRESS='127.0.0.1:7233'" ;; \
	  mongo)    echo "# MongoDB instead of Postgres: unset DATABASE_URL, then"; echo "export MONGODB_URI='mongodb://127.0.0.1:27017/?replicaSet=rs0&directConnection=true'" ;; \
	esac; done

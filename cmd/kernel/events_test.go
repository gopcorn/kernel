// cmd/kernel/events_test.go

package main

import (
	"strings"
	"testing"
)

// Every storage with every broker. Only Postgres starts without KERNEL_EVENTS.
func TestBrokerNeedsAnOutboxOrAnExplicitChoice(t *testing.T) {
	storages := map[string]string{"Postgres": "DATABASE_URL", "MariaDB": "MARIADB_DSN", "SQLite": "SQLITE_DIR", "MongoDB": "MONGODB_URI", "in-memory storage": ""}
	brokers := []string{"RABBITMQ_URL", "KAFKA_BROKERS", "NATS_URL", "STREAMS_URL"}
	for sname, svar := range storages {
		for _, bvar := range brokers {
			for _, mode := range []string{"", "durable", "at-most-once"} {
				env := map[string]string{bvar: "x", "KERNEL_EVENTS": mode}
				if svar != "" {
					env[svar] = "x"
				}
				getenv := func(k string) string { return env[k] }
				err := checkEventDurability(getenv, sname == "Postgres")
				wantErr := sname != "Postgres" && mode != "at-most-once"
				if (err != nil) != wantErr {
					t.Errorf("%s + %s + KERNEL_EVENTS=%q: err = %v, wantErr %v", sname, bvar, mode, err, wantErr)
				}
				if err != nil && (!strings.Contains(err.Error(), sname) || !strings.Contains(err.Error(), bvar) || !strings.Contains(err.Error(), "KERNEL_EVENTS=at-most-once")) {
					t.Errorf("the message must name the storage, the broker and the setting: %v", err)
				}
			}
		}
	}
}

func TestNoBrokerNeedsNoChoiceAndBadValuesAreRefused(t *testing.T) {
	env := map[string]string{"MARIADB_DSN": "x"}
	if err := checkEventDurability(func(k string) string { return env[k] }, false); err != nil {
		t.Fatalf("no broker: %v", err)
	}
	env["KERNEL_EVENTS"] = "sometimes"
	if err := checkEventDurability(func(k string) string { return env[k] }, false); err == nil {
		t.Fatal("an unknown value must be refused")
	}
}

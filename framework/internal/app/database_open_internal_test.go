package app

import (
	"context"
	stdsql "database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/kitsunium/sdk/pkg/v1/data/sql"
	"github.com/kitsunium/sdk/pkg/v1/observe/logger"
	"github.com/kitsunium/sdk/pkg/v1/security/secret"
)

// closeFailing is a connector whose pool cannot be closed: what the pool's
// Close returns is what the connector's does.
type closeFailing struct {
	driver.Connector
	text string
}

func (c closeFailing) Close() error { return errors.New(c.text) }

// closeFailingEngine opens the fake's pool on a connector that fails to close.
type closeFailingEngine struct {
	fakeEngine
	text string
}

func (e closeFailingEngine) Open(v secret.Value, current func(context.Context) (secret.Value, error)) (*stdsql.DB, error) {
	return stdsql.OpenDB(closeFailing{Connector: &fakeConnector{f: e.f, current: current}, text: e.text}), nil
}

// A pool refused by the store subsystem that cannot be closed either yields
// the refusal alone: what the driver said of the close is not carried in the
// returned error, and is logged through its public text.
func TestOpenDatabaseKeepsTheClosersTextOutOfTheError(t *testing.T) {
	const driverText = "driver close: password authentication failed for user ledger_admin at db.internal"
	withoutStores(t)
	t.Setenv("LEDGER_DATABASE_URL", "fake://ledger:pw@db.example/main?tls=verify-full")
	engine := closeFailingEngine{fakeEngine: fakeEngine{NewFakeDB(sql.DialectPostgres)}, text: driverText}
	a := NewApp("ledger", NewService("ledger", "Keeps.")).With(InMemory(), Database("database", engine))
	var logs strings.Builder
	sink, err := logger.NewWriterSink(&logs)
	if err != nil {
		t.Fatal(err)
	}
	a.log, err = logger.NewWithSink(logger.SinkConfig{Sink: sink, Encoder: logger.NewJSONEncoder(), MinLevel: logger.LevelDebug})
	if err != nil {
		t.Fatal(err)
	}
	o, err := a.openDatabase(context.Background(), a.opts.databases[0])
	if o != nil || err == nil {
		t.Fatalf("openDatabase = %v, %v, want the store subsystem's refusal", o, err)
	}
	if strings.Contains(err.Error(), "password authentication") {
		t.Errorf("the closer's text is in the returned error: %v", err)
	}
	if !strings.Contains(logs.String(), "could not be closed") {
		t.Errorf("the failed close is not logged: %q", logs.String())
	}
	if strings.Contains(logs.String(), "ledger_admin") {
		t.Errorf("the closer's text is in the log: %q", logs.String())
	}
}

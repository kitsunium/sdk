// Package sql_test verifies the public facade: that the aliases really are
// aliases, that the ergonomic helper passes the options it claims to, and
// that the domain's refusals survive the trip to pkg/v1.
package sql_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kitsunium/sdk/pkg/v1/data/sql"
	pkgerrs "github.com/kitsunium/sdk/pkg/v1/errs"
)

// TestParseDialectRefusalsSurviveTheFacade pins that a consumer gets the same
// two distinct answers the domain makes: an engine we decline, and a name we
// do not know.
func TestParseDialectRefusalsSurviveTheFacade(t *testing.T) {
	t.Parallel()
	if _, err := sql.ParseDialect("sqlserver"); !errors.Is(err, sql.DialectRefused) {
		t.Fatalf("ParseDialect(sqlserver) = %v, want DialectRefused", err)
	}
	if _, err := sql.ParseDialect("nosuchengine"); !errors.Is(err, sql.UnknownDialect) {
		t.Fatalf("ParseDialect(nosuchengine) = %v, want UnknownDialect", err)
	}
	dialect, err := sql.ParseDialect("postgres")
	if err != nil || dialect != sql.DialectPostgres {
		t.Fatalf("ParseDialect(postgres) = (%v, %v)", dialect, err)
	}
}

// TestNewTransactorRefusesAnIncompleteConfig pins that the pool policy's
// refusal reaches a consumer rather than being swallowed by the facade.
func TestNewTransactorRefusesAnIncompleteConfig(t *testing.T) {
	t.Parallel()
	if _, err := sql.NewTransactor(sql.Config{}); !errors.Is(err, sql.ConfigInvalid) {
		t.Fatalf("NewTransactor(zero) = %v, want ConfigInvalid", err)
	}
}

// TestTransactPassesTheZeroOptions pins what the ergonomic helper actually
// does. It is the only behaviour the helper has, so it is the only thing
// worth asserting — and asserting it here is what stops someone "improving"
// it into a read-only default.
func TestTransactPassesTheZeroOptions(t *testing.T) {
	t.Parallel()
	spy := &recordingTransactor{}
	if err := sql.Transact(t.Context(), spy, nil); err != nil {
		t.Fatalf("Transact: %v", err)
	}
	if !spy.opts.IsZero() {
		t.Fatalf("Transact passed %+v, want the zero options", spy.opts)
	}
}

// TestMigrationValidatesThroughTheAlias pins that Migration really is the
// core value type — a copy would drift.
func TestMigrationValidatesThroughTheAlias(t *testing.T) {
	t.Parallel()
	migration := sql.Migration{Version: 1, Name: "one", Up: sql.Statements("SELECT 1")}
	if err := migration.Validate(); !errors.Is(err, sql.InvalidMigration) {
		t.Fatalf("Validate() with a nil Down = %v, want InvalidMigration", err)
	}
	migration.Down = sql.Irreversible
	if err := migration.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil once Down is stated out loud", err)
	}
}

// TestTheDialectSpellsItsVocabularyThroughTheAlias pins the claim the Dialect
// alias's comment makes: a consumer writing its own SQL reaches the engine's
// marker, quoting and row-lock clauses without importing anything internal,
// and gets the text the SDK's own statements are spelled with.
func TestTheDialectSpellsItsVocabularyThroughTheAlias(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, got, want string
	}{
		{"PostgreSQL's second marker", sql.DialectPostgres.Placeholder(2), "$2"},
		{"MySQL's second marker", sql.DialectMySQL.Placeholder(2), "?"},
		{"MySQL's quoted keyword", sql.DialectMySQL.QuoteIdent("order"), "`order`"},
		{"SQLite's quoted keyword", sql.DialectSQLite.QuoteIdent("order"), `"order"`},
		{"PostgreSQL's row lock", sql.DialectPostgres.ForUpdate(), " FOR UPDATE"},
		{"SQLite's row lock, which is its write lock", sql.DialectSQLite.ForUpdateSkipLocked(), ""},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

// TestIrreversibleIsMatchableFromTheFacade pins that a caller can route on the
// declaration without importing anything internal.
func TestIrreversibleIsMatchableFromTheFacade(t *testing.T) {
	t.Parallel()
	if err := sql.Irreversible(t.Context(), nil); !errors.Is(err, sql.MigrationIrreversible) {
		t.Fatalf("Irreversible() = %v, want MigrationIrreversible", err)
	}
}

// TestTheDocumentedCodeMatchingActuallyCompiles pins the two spellings the
// package documentation offers a consumer. A doc comment naming a symbol that
// does not exist is the divergence CLAUDE.md rule 11 is about, and the only
// way to keep it honest is to run it.
func TestTheDocumentedCodeMatchingActuallyCompiles(t *testing.T) {
	t.Parallel()
	//: the refusal a consumer can actually provoke without a database.
	_, err := sql.NewTransactor(sql.Config{})
	if !errors.Is(err, sql.ConfigInvalid) {
		t.Fatalf("NewTransactor(zero) = %v, want ConfigInvalid by errors.Is", err)
	}
	//: the same verdict, reached by its ADR 0005 dotted quad.
	configInvalidCode, ok := pkgerrs.CodeOf(sql.ConfigInvalid)
	if !ok || !pkgerrs.HasCode(err, configInvalidCode) {
		t.Fatalf("HasCode(%v, ConfigInvalid.Code()) = false, want true", err)
	}
}

// TestNoPublicMessageReachesTheConsumerWithInfrastructure pins the security
// property at the layer that matters — the one a consumer renders to a user.
// The Public half is wire-safe by contract, so it must never spell a host, a
// DSN, a table or a SQL keyword.
func TestNoPublicMessageReachesTheConsumerWithInfrastructure(t *testing.T) {
	t.Parallel()
	//: a slice, so the report walks the facade's sentinels in DECLARATION
	//: order — core's five first, then service's twenty — and a failure
	//: points at the block the offending Public was written in.
	sentinels := []struct {
		name     string
		sentinel error
	}{
		{"UnknownDialect", sql.UnknownDialect},
		{"DialectRefused", sql.DialectRefused},
		{"NestedIsolation", sql.NestedIsolation},
		{"InvalidMigration", sql.InvalidMigration},
		{"MigrationIrreversible", sql.MigrationIrreversible},
		{"ConfigInvalid", sql.ConfigInvalid},
		{"PoolMisconfigured", sql.PoolMisconfigured},
		{"BeginFailed", sql.BeginFailed},
		{"CommitFailed", sql.CommitFailed},
		{"RollbackFailed", sql.RollbackFailed},
		{"SavepointFailed", sql.SavepointFailed},
		{"TxPoisoned", sql.TxPoisoned},
		{"TxClosed", sql.TxClosed},
		{"HealthCheckFailed", sql.HealthCheckFailed},
		{"HealthCheckTimeout", sql.HealthCheckTimeout},
		{"MigrationFailed", sql.MigrationFailed},
		{"MigrationOutOfOrder", sql.MigrationOutOfOrder},
		{"MigrationLockUnsupported", sql.MigrationLockUnsupported},
		{"MigrationLockTimeout", sql.MigrationLockTimeout},
		{"MigrationUnknownVersion", sql.MigrationUnknownVersion},
		{"VersionTableInvalid", sql.VersionTableInvalid},
		{"DuplicateMigration", sql.DuplicateMigration},
		{"MigrationChanged", sql.MigrationChanged},
		{"TxRetriesExhausted", sql.TxRetriesExhausted},
		{"StatementTimedOut", sql.StatementTimedOut},
	}
	//: the maximum a Public may be, per CLAUDE.md rule 4.
	const maxPublic int = 120
	for _, tc := range sentinels {
		publicText, _ := pkgerrs.PublicOf(tc.sentinel)
		name, public := tc.name, publicText
		if public == "" {
			t.Errorf("%s: Public is empty", name)
		}
		if runes := len([]rune(public)); runes > maxPublic {
			t.Errorf("%s: Public is %d runes, want <= %d", name, runes, maxPublic)
		}
		if strings.ContainsAny(public, "\n\r") {
			t.Errorf("%s: Public carries a newline", name)
		}
		//: the words a leak would spell. A Public naming any of them is
		//: describing infrastructure rather than a class of failure.
		for _, banned := range []string{
			"postgres://", "mysql://", "@", "SELECT", "INSERT", "DELETE", "password", "dsn",
		} {
			if strings.Contains(strings.ToLower(public), strings.ToLower(banned)) {
				t.Errorf("%s: Public %q contains %q", name, public, banned)
			}
		}
	}
}

// recordingTransactor captures the options the facade passed through.
type recordingTransactor struct {
	// opts is the options value Transact was called with.
	opts sql.TxOptions
}

// Transact records the options and runs nothing.
func (r *recordingTransactor) Transact(_ context.Context, opts sql.TxOptions, _ sql.TxFunc) error {
	r.opts = opts
	return nil
}

package migrate

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	authstore "github.com/gsoultan/panmail/internal/auth/repositories/stores/postgres"
	emailentities "github.com/gsoultan/panmail/internal/email/repositories/entities"
	emailstore "github.com/gsoultan/panmail/internal/email/repositories/stores/postgres"
	tenantstore "github.com/gsoultan/panmail/internal/tenant/repositories/stores/postgres"
	"github.com/gsoultan/panmail/pkg/db"
)

// A SQLite database written before storm holds its ids as text and its times
// in whatever shape the driver chose: Go's String() form, zone name and
// monotonic reading included. After the upgrade step every one of those rows
// has to read back through the storm stores exactly as it was written, in
// the order it was written, with its foreign keys intact.
func TestStormValuesUpgradeKeepsOldRowsReadable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	sqlDB, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	// The schema as the release before this one left it.
	all, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	var before []migration
	for _, m := range all {
		if m.version < stormValuesVersion {
			before = append(before, m)
		}
	}
	if err := run(ctx, sqlDB, DialectSQLite, migrationLockKey, before); err != nil {
		t.Fatalf("migrating to the old schema: %v", err)
	}

	// Rows as the old stores wrote them: string ids, time.Time handed to the
	// driver as it came.
	wib := time.FixedZone("WIB", 7*60*60)
	tenantID, userID := uuid.NewString(), uuid.NewString()
	created := time.Date(2026, 8, 9, 17, 15, 18, 415063000, wib)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := sqlDB.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO tenants (id, name, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		tenantID, "Acme", created, created)
	exec(`INSERT INTO users (id, tenant_id, email, password, name, role, created_at, updated_at)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, tenantID, "a@example.com", "hashed", "A", "USER_ROLE_ADMIN", created, created)
	exec(`INSERT INTO user_tenants (user_id, tenant_id, role, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		userID, tenantID, "USER_ROLE_ADMIN", created, created)

	// Two queued messages, the later one written from time.Now() so it
	// carries a monotonic reading, and in another zone from the first.
	older, newer := uuid.NewString(), uuid.NewString()
	due := time.Now().Add(-time.Minute)
	exec(`INSERT INTO outbox (id, tenant_id, request, status, retry_count, next_retry_at, last_error, created_at, updated_at)
	      VALUES (?, ?, ?, 'PENDING', 0, ?, '', ?, ?)`,
		older, tenantID, `{"to":"x@example.com"}`, due.In(wib), created, created)
	exec(`INSERT INTO outbox (id, tenant_id, request, status, retry_count, next_retry_at, last_error, created_at, updated_at)
	      VALUES (?, ?, ?, 'PENDING', 0, ?, '', ?, ?)`,
		newer, tenantID, `{"to":"y@example.com"}`, due, time.Now(), time.Now())

	if err := Run(sqlDB, DialectSQLite); err != nil {
		t.Fatalf("upgrading: %v", err)
	}

	backups, _ := filepath.Glob(path + ".before-storm-*")
	if len(backups) != 1 {
		t.Errorf("found %d backups beside the database; want 1 taken before the conversion", len(backups))
	}

	conn := db.NewConnection(sqlDB)
	tenant, err := tenantstore.NewStore(conn).GetByID(ctx, tenantID)
	if err != nil || tenant == nil {
		t.Fatalf("the tenant written before the upgrade is not found: %v", err)
	}
	if tenant.Name != "Acme" || !tenant.CreatedAt.Equal(created) {
		t.Errorf("tenant read back as %q created %v; want Acme created %v", tenant.Name, tenant.CreatedAt, created)
	}

	users, _, err := authstore.NewStore(conn).ListByTenantID(ctx, tenantID, 10, "")
	if err != nil || len(users) != 1 || users[0].ID != userID {
		t.Fatalf("the tenant's user is not listed after the upgrade: %v (%d users)", err, len(users))
	}

	claimed, err := emailstore.NewOutboxStore(conn).ClaimPending(ctx, 10, time.Minute)
	if err != nil {
		t.Fatalf("ClaimPending: %v", err)
	}
	if len(claimed) != 2 {
		t.Fatalf("claimed %d messages; want both queued before the upgrade", len(claimed))
	}
	if claimed[0].ID != older || claimed[1].ID != newer {
		t.Errorf("claimed %s then %s; want the older message first", claimed[0].ID, claimed[1].ID)
	}
	if claimed[0].Status != emailentities.OutboxStatusSending || string(claimed[0].Request) != `{"to":"x@example.com"}` {
		t.Errorf("claimed message read back as %s with %s", claimed[0].Status, claimed[0].Request)
	}

	var violations int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM pragma_foreign_key_check`).Scan(&violations); err != nil {
		t.Fatal(err)
	}
	if violations != 0 {
		t.Errorf("%d foreign key violations after the upgrade", violations)
	}

	// Done once: a second boot finds nothing to convert and copies nothing.
	if err := Run(sqlDB, DialectSQLite); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if needed, err := needsStormValues(ctx, sqlDB); err != nil || needed {
		t.Errorf("values still pending after the upgrade: %v, %v", needed, err)
	}
	backups, _ = filepath.Glob(path + ".before-storm-*")
	if len(backups) != 1 {
		t.Errorf("found %d backups after a second boot; want still 1", len(backups))
	}
}

// Every shape the old rows can hold reads as the instant it was written.
func TestParseLegacyTime(t *testing.T) {
	want := time.Date(2026, 8, 9, 10, 15, 18, 415063000, time.UTC)
	for _, raw := range []string{
		"2026-08-09 17:15:18.415063 +0700 WIB",
		"2026-08-09 17:15:18.415063 +0700 WIB m=+89.033435334",
		"2026-08-09 17:15:18.415063 +0700 +07 m=-59.9",
		"2026-08-09 10:15:18.415063 +0000 UTC",
		"2026-08-09T17:15:18.415063+07:00",
		"2026-08-09T10:15:18.415063Z",
		"2026-08-09 10:15:18.415063",
	} {
		got, ok := parseLegacyTime(raw)
		if !ok || !got.Equal(want) {
			t.Errorf("parseLegacyTime(%q) = %v, %v; want %v", raw, got, ok, want)
		}
	}
	if _, ok := parseLegacyTime("yesterday"); ok {
		t.Error("parseLegacyTime accepted text that is not a time")
	}
}

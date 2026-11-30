package session

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Real Postgres (TEST_POSTGRES_DSN; skipped without it): concurrent Rotate of
// the same token must never revoke the session nor hand two clients a stranded
// secret, and AutoMigrate must keep the NOT NULL/DEFAULT columns.
func TestPostgres_ConcurrentRotate(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	s := New(db)
	if err := s.AutoMigrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	is, err := s.Issue(ctx, IssueInput{UserID: uuid.New(), OrganizationID: uuid.New()}, Policy{ReuseGrace: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec("DELETE FROM metacore_auth_sessions WHERE id = ?", is.Session.ID) })

	const n = 8
	var wg sync.WaitGroup
	results := make([]*Issued, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = s.Rotate(ctx, is.Token, Meta{}, Policy{ReuseGrace: 30 * time.Second})
		}(i)
	}
	wg.Wait()
	ok := 0
	for i := range results {
		if errs[i] == nil {
			ok++
		} else if errs[i] != ErrConcurrent {
			t.Fatalf("unexpected error %v", errs[i])
		}
	}
	if ok == 0 {
		t.Fatal("at least one concurrent rotation must succeed")
	}
	if active, _ := s.IsActive(ctx, is.Session.ID); !active {
		t.Fatal("concurrent rotation must never revoke the session")
	}
	var notNull, def string
	db.Raw(`SELECT is_nullable, COALESCE(column_default,'') FROM information_schema.columns WHERE table_name='metacore_auth_sessions' AND column_name='remember'`).Row().Scan(&notNull, &def)
	if notNull != "NO" || def == "" {
		t.Fatalf("remember must stay NOT NULL DEFAULT: %q %q", notNull, def)
	}
}

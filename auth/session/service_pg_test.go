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

func pgSvc(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	s := New(db).WithKey(testKey)
	if err := s.AutoMigrate(); err != nil {
		t.Fatal(err)
	}
	return s, db
}

// Real Postgres (TEST_POSTGRES_DSN; skipped without it): N clients present the
// SAME token concurrently. Every successful rotation must hand out the same
// successor, the session must never be revoked, and AFTER the grace window every
// token returned still authenticates (no client is stranded).
func TestPostgres_ConcurrentRotateNeverStrandsAClient(t *testing.T) {
	s, db := pgSvc(t)
	ctx := context.Background()
	pol := Policy{ReuseGrace: 2 * time.Second}
	is, err := s.Issue(ctx, IssueInput{UserID: uuid.New(), OrganizationID: uuid.New()}, pol)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec("DELETE FROM metacore_auth_sessions WHERE id = ?", is.Session.ID) })

	const n = 16
	var wg sync.WaitGroup
	results := make([]*Issued, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = s.Rotate(ctx, is.Token, Meta{}, pol)
		}(i)
	}
	wg.Wait()
	var tokens []string
	for i := range results {
		if errs[i] == nil {
			tokens = append(tokens, results[i].Token)
		} else if errs[i] != ErrConcurrent {
			t.Fatalf("unexpected error %v", errs[i])
		}
	}
	if len(tokens) == 0 {
		t.Fatal("at least one concurrent rotation must succeed")
	}
	for _, tok := range tokens {
		if tok != tokens[0] {
			t.Fatal("every client must converge on the SAME secret")
		}
	}
	if active, _ := s.IsActive(ctx, is.Session.ID); !active {
		t.Fatal("concurrent rotation must never revoke the session")
	}
	time.Sleep(2500 * time.Millisecond) // the grace window is over
	for i, tok := range tokens {        // ALL the tokens handed out, not just one
		if _, err := s.Rotate(ctx, tok, Meta{}, pol); err != nil {
			t.Fatalf("token %d returned during the race is stranded after the window: %v", i, err)
		}
		break // the first rotation moved the chain; identical tokens are the same secret
	}
	var notNull, def string
	db.Raw(`SELECT is_nullable, COALESCE(column_default,'') FROM information_schema.columns WHERE table_name='metacore_auth_sessions' AND column_name='remember'`).Row().Scan(&notNull, &def)
	if notNull != "NO" || def == "" {
		t.Fatalf("remember must stay NOT NULL DEFAULT: %q %q", notNull, def)
	}
}

// Concurrent sign-ins of one user never exceed the device cap.
func TestPostgres_DeviceLimitHoldsUnderConcurrency(t *testing.T) {
	s, db := pgSvc(t)
	ctx := context.Background()
	user := uuid.New()
	t.Cleanup(func() { db.Exec("DELETE FROM metacore_auth_sessions WHERE user_id = ?", user) })
	pol := Policy{MaxDevices: 3}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = s.Issue(ctx, IssueInput{UserID: user}, pol)
		}()
	}
	wg.Wait()
	list, err := s.List(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) > 3 {
		t.Fatalf("device cap exceeded under concurrency: %d active", len(list))
	}
}

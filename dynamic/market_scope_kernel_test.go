package dynamic

import (
	"testing"

	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
	"gorm.io/gorm"
)

// El alcance por mercado es OPT-IN (se intento volverlo obligatorio en #716 y
// se revirtio): dynamic.New no envuelve el scoper del host, de modo que un
// tenant sin mercados ve exactamente el scoper que entrego.
func TestServiceDoesNotWrapMarketScoperByDefault(t *testing.T) {
	svc := newScoperOnlyService(t, nil)

	if _, ok := svc.scope.(MarketScoper); ok {
		t.Fatalf("el motor no debe envolver MarketScoper por defecto, es %T", svc.scope)
	}
	if _, ok := svc.scope.(OrganizationScoper); !ok {
		t.Fatalf("sin scoper del host debe quedar OrganizationScoper, es %T", svc.scope)
	}
}

// El scoper del host se respeta tal cual (sin envolver ni reemplazar).
func TestServiceKeepsHostScoperUntouched(t *testing.T) {
	host := OrganizationScoper{}
	svc := newScoperOnlyService(t, host)
	if _, ok := svc.scope.(OrganizationScoper); !ok {
		t.Fatalf("el scoper del host debe conservarse, es %T", svc.scope)
	}

	// Un host que SI opta por mercados lo compone el mismo y no se envuelve dos veces.
	optIn := MarketScoper{Inner: OrganizationScoper{}}
	svc = newScoperOnlyService(t, optIn)
	ms, ok := svc.scope.(MarketScoper)
	if !ok {
		t.Fatalf("el MarketScoper del host debe conservarse, es %T", svc.scope)
	}
	if _, ok := ms.Inner.(MarketScoper); ok {
		t.Fatalf("MarketScoper envuelto dos veces")
	}
}

// newScoperOnlyService builds a Service whose scoper can be inspected without
// touching a database (New only needs DB and Metadata to be non-nil).
func newScoperOnlyService(t *testing.T, scoper TenantScoper) *Service {
	t.Helper()
	modelbase.Register("test_products", func() modelbase.ModelDefiner { return &TestProduct{} })
	meta := metadata.New(metadata.Config{CacheTTL: -1})
	return New(Config{AllowUnconfiguredPermissions: true, DB: &gorm.DB{}, Metadata: meta, Scoper: scoper})
}

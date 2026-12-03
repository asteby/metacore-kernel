package dynamic

import (
	"context"
	"fmt"
)

type inlinePlanLockKey struct{}

// atomicInlineChildSupported fails closed for operations whose additional
// writes or external effects do not yet join the inline transaction.
func (s *Service) atomicInlineChildSupported(ctx context.Context, model string, input map[string]any) error {
	unsupported := func(feature string) error {
		return fmt.Errorf("%w: inline child %s: %s", ErrAtomicRelatedWritesUnsupported, model, feature)
	}
	if _, ok := input[InlineChildrenKey]; ok {
		return unsupported("nested children")
	}
	for _, rel := range s.resolveRelations(ctx, model) {
		if rel.isM2M() && rel.valid() {
			return unsupported("many-to-many relations")
		}
	}
	if len(s.resolveExtensions(ctx, model)) > 0 {
		return unsupported("extensions")
	}
	if s.resolveStageMachine(ctx, model) != nil {
		return unsupported("stage machine")
	}
	if _, ok := s.resolveSequences(ctx, model); ok {
		return unsupported("sequences")
	}
	if s.resolveStamps(ctx, model) != nil {
		return unsupported("stamps or grants")
	}
	if s.resolveConstraints(ctx, model) != nil {
		return unsupported("constraints or approvals")
	}
	lines, err := s.takeDocumentLines(ctx, model, cloneMap(input))
	if err != nil {
		return err
	}
	if lines != nil {
		return unsupported("document lines")
	}
	return nil
}

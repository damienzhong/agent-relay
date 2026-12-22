package app

import (
	"context"

	"agentrelay/internal/team"
)

// PostProduct is what a delivered product version's Result does, run
// synchronously (the end-to-end tests over devchat).
func (sys *System) PostProduct(ctx context.Context, c team.Card) { sys.postProduct(ctx, c) }

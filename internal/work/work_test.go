package work

import (
	"context"
	"errors"
	"testing"
)

func TestFixedPointTileAndCancellation(t *testing.T) {
	spec := Spec{Kind: Kind, Width: 16, Height: 16, Iterations: 48, Rows: 8}
	first, err := Render(t.Context(), Tile{Spec: spec, Start: 0, End: 8})
	if err != nil || len(first) != 128 || first[0] != 5 {
		t.Fatalf("escaped corner: %v %v", first, err)
	}
	second, err := Render(t.Context(), Tile{Spec: spec, Start: 8, End: 16})
	if err != nil || len(second) != 128 || second[8] != 0 {
		t.Fatalf("inside point: %v %v", second, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if pixels, err := Render(ctx, Tile{Spec: spec, Start: 0, End: 8}); pixels != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled tile: %v %v", pixels, err)
	}
}

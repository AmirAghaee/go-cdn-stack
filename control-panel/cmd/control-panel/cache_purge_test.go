package main

import (
	"slices"
	"testing"
)

func TestPurgeEdgeNames(t *testing.T) {
	for _, inventory := range []string{
		`["west", "east"]`,
		`{"west":"previous west token","east":"previous east token"}`,
	} {
		names, err := purgeEdgeNames(inventory)
		if err != nil || !slices.Equal(names, []string{"east", "west"}) {
			t.Fatalf("inventory = %v, %v", names, err)
		}
	}
	for _, inventory := range []string{`null`, `["east", "east"]`, `["edge.with.dots"]`} {
		if _, err := purgeEdgeNames(inventory); err == nil {
			t.Errorf("accepted invalid inventory %s", inventory)
		}
	}
}

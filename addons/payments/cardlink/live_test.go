package main

import (
	"testing"

	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
)

// TestLive asks Cardlink itself, with the keys of a file outside of the repository (addons/README.md).
func TestLive(t *testing.T) { providertest.Live(t, manifestJSON, run) }

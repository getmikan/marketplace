package main

import (
	"testing"

	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
)

func TestLive(t *testing.T) { providertest.Live(t, manifestJSON, run) }

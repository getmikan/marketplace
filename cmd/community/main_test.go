package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/getmikan/marketplace/internal/catalog"
)

// The official catalog's ids come only from a catalog under its own signature, index.json.sig2
// by the catalog's key: index.json.sig, the release key's signature for the panels before
// 0.5.1.1, is not looked at, and a .sig2 by another key is refused.
func TestOfficialIDsNeedTheCatalogsSignature(t *testing.T) {
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "index.json")
	data := []byte(`{"version":1,"updated":"2026-12-13T00:00:00Z","adapters":[]}`)
	write := func(name string, content []byte) {
		t.Helper()
		if err := os.WriteFile(name, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(file, data)
	write(file+".sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(other, data))+"\n"))
	if _, err := officialIDs(context.Background(), file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a catalog with index.json.sig alone: %v, want index.json.sig2 missing", err)
	}
	write(file+catalog.SigSuffix, []byte(catalog.SignIn(catalog.Context, data, other)+"\n"))
	if _, err := officialIDs(context.Background(), file); !errors.Is(err, catalog.ErrSignature) {
		t.Fatalf("index.json.sig2 by another key: %v", err)
	}
}

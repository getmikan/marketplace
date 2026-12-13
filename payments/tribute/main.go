// adapter-tribute is the mikan payment adapter for Tribute's digital products (protocol v1,
// PROTOCOL.md).
package main

import (
	_ "embed"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/getmikan/marketplace/internal/adapter"
	"github.com/getmikan/marketplace/internal/catalog"
)

//go:embed adapter.json
var manifestJSON []byte

func main() {
	m, err := catalog.ParseManifest(manifestJSON)
	if err == nil {
		log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		err = adapter.Run(newTribute("https://tribute.tg/api/v1", adapter.HTTPClient(), m, log, time.Now))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "adapter-tribute:", err)
		os.Exit(1)
	}
}

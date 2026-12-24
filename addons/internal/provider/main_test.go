package provider_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/getmikan/marketplace/addons/internal/provider"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// asAdapter makes this test binary the program of an adapter, for the tests of Main.
const asAdapter = "PROVIDER_TEST_MANIFEST"

func TestMain(m *testing.M) {
	if raw, ok := os.LookupEnv(asAdapter); ok {
		provider.Main([]byte(raw), func(provider.Deps) provider.Provider { panic("the adapter is made") })
		return
	}
	os.Exit(m.Run())
}

// The host asks an image what is in it with no network, no environment and a file system it cannot
// write to.
func TestSelfCheck(t *testing.T) {
	c := exec.Command(os.Args[0], "--mikan-self-check")
	c.Env = []string{asAdapter + "=" + string(manifestOf()), "SYSTEMROOT=" + os.Getenv("SYSTEMROOT")}
	c.Dir = t.TempDir()
	out, err := c.Output()
	if want := `{"ref":"getmikan/example","version":"3.0.0","addon_api":">=3.0 <4"}` + "\n"; err != nil || string(out) != want {
		t.Errorf("%s, %v, want %s", out, err, want)
	}
	if left, err := os.ReadDir(c.Dir); err != nil || len(left) > 0 {
		t.Errorf("the self-check left %v, %v", left, err)
	}
}

// The manifest of the tests is a template, as those in the repository are: TestSelfCheck and all the
// others run on the zeros the build of the catalog replaces.
func TestManifestIsATemplate(t *testing.T) {
	if !strings.Contains(manifestJSON, `"`+trustdoc.ZeroKey+`"`) {
		t.Errorf("publisher.key is not %s", trustdoc.ZeroKey)
	}
}

func TestManifestGoesWithTheAdapter(t *testing.T) {
	type noRefund struct{ provider.Provider }
	for name, c := range map[string]struct {
		raw []byte
		of  provider.Provider
	}{
		"no manifest":           {[]byte("{}"), &shop{}},
		"no payments":           {manifestOf(`"payment"`, `"optional:payment"`), &shop{}},
		"refunds nobody can do": {manifestOf(), noRefund{&shop{}}},
	} {
		if err := provider.Run(t.Context(), c.raw, func(provider.Deps) provider.Provider { return c.of }); err == nil {
			t.Errorf("%s: the adapter runs", name)
		}
	}
	p, _ := start(t, noRefund{&shop{}}, `"refund", `, ``)
	if a := p.do("refund", refundItem).String(); a != "not_found retry=false" {
		t.Errorf("a refund without the capability: %s", a)
	}
}

// A panic fails its item alone, and what the adapter panicked with stays out of the journal.
func TestPanic(t *testing.T) {
	var with any
	p, _ := start(t, &shop{status: func(context.Context, *provider.Call, string) (provider.Status, error) {
		if with != nil {
			panic(with)
		}
		var none map[string]int
		none["a"]++
		return provider.Status{}, nil
	}})
	for _, with = range []any{nil, "of buyer@example.com", errors.New("of buyer@example.com")} {
		if a := p.do("status", statusItem).String(); a != "internal_error retry=true" {
			t.Errorf("a panic with %v: %s", with, a)
		}
	}
	wantNothingOfTheBuyer(t, p)
	for _, text := range []string{"assignment to entry in nil map", "provider_test.TestPanic"} {
		if !strings.Contains(p.journal.String(), text) {
			t.Errorf("the journal does not say %q:\n%s", text, p.journal.String())
		}
	}
	if a := p.do("webhook", webhookItem); !a.OK {
		t.Errorf("after the panics: %s", a)
	}
}

// An adapter that is told to stop answers what it has in hand.
func TestStop(t *testing.T) {
	p, stop := start(t, asking())
	arrived, release := make(chan struct{}), make(chan struct{})
	p.ask = func(w http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-release
		fetched(200, "{}")(w, r)
	}
	answered := p.put("status", 40*time.Second, statusItem)
	<-arrived
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	time.Sleep(100 * time.Millisecond) // for the stop to have begun
	close(release)
	if a := <-answered; !a.OK {
		t.Errorf("the item in hand: %s", a)
	}
	<-stopped
}

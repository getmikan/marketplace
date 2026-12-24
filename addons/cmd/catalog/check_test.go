package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/official"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// official puts the adapter and the bot into the world as the contract wants them.
func (w *world) official() {
	w.t.Helper()
	w.write("payments/yookassa/"+trustdoc.ManifestFile, readFile(w.t, "../../payments/yookassa/"+trustdoc.ManifestFile))
	w.write("tools/telegram/"+trustdoc.ManifestFile, readFile(w.t, "../../internal/official/testdata/telegram.json"))
	w.write("tools/telegram/Dockerfile", "RUN ! go list -deps ./cmd/mikan-telegram | grep mikan/internal/panel\n")
}

// edit changes a file of the world.
func (w *world) edit(name string, oldNew ...string) {
	w.t.Helper()
	body := readFile(w.t, filepath.Join(w.dir, filepath.FromSlash(name)))
	w.write(name, strings.NewReplacer(oldNew...).Replace(body))
}

func (w *world) check(more ...string) (string, error) {
	return w.run(append([]string{"check", "-dir", w.dir, "-key", textOf("catalog")}, more...)...)
}

// TestCheckHere: the addons of this repository hold to the contract.
func TestCheckHere(t *testing.T) {
	w := newWorld(t)
	if out, err := w.run("check", "-dir", "../..", "-offline"); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestCheck(t *testing.T) {
	w := newWorld(t)
	w.official()
	asked := 0
	w.github = func(token string) *github.Client {
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			asked++
			http.NotFound(rw, r) // mikan has no such commit
		}))
		t.Cleanup(srv.Close)
		client := github.New(token, "")
		client.API = srv.URL
		return client
	}
	out, err := w.check("-previous", w.prev)
	refused(t, "a commit nobody has", err, "getmikan/telegram: build_from_commit: neither dev nor main")
	for _, want := range []string{"getmikan/yookassa 3.0.0, new to the catalog", "+ api_hosts api.yookassa.ru", "+ permission users:read{subject, pii}"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q does not say %q", out, want)
		}
	}
	if out, err := w.check("-offline"); err != nil || !strings.Contains(out, "Nobody has asked GitHub") {
		t.Errorf("without the network: %q, %v", out, err)
	}

	w.release("-first")
	asked = 0
	if out, err := w.check("-previous", w.prev); err != nil || asked != 0 || strings.Contains(out, "+ ") {
		t.Errorf("a published bot: %d questions, %q, %v", asked, out, err)
	}
	w.edit("payments/yookassa/"+trustdoc.ManifestFile, `"version": "3.0.0"`, `"version": "3.1.0"`, `"yoomoney.ru"`, `"pay.example.com"`, `"required": [`, `"required": ["receipt_vat_code",`)
	out, err = w.check("-previous", w.prev)
	refused(t, "another host", err, "getmikan/yookassa: /contributes/payment/checkout_hosts is not as in the sample")
	refused(t, "a new demand", err, "receipt_vat_code is required, and 3.0.0 did without it")
	if !strings.Contains(out, "getmikan/yookassa 3.1.0, after 3.0.0\n\n    + checkout_hosts pay.example.com\n    - checkout_hosts yoomoney.ru\n") {
		t.Errorf("what is new: %q", out)
	}
}

func TestCheckOtherAddons(t *testing.T) {
	w := newWorld(t)
	w.write("tools/telegram/"+trustdoc.ManifestFile, "broken")
	_, err := w.check("-offline")
	refused(t, "a broken manifest", err, "tools/telegram/"+trustdoc.ManifestFile)

	w = newWorld(t)
	w.official()
	w.write("tools/radio/"+trustdoc.ManifestFile, template("getmikan/radio", "3.0.0", marketplaceRepo, "ghcr.io/getmikan/tool-radio"))
	w.write(revokedFile, `{"keys": [], "refs": [{"ref": "getmikan/telegram", "reason": "gone", "at": "2027-02-01T00:00:00Z"}], "versions": [], "min_safe": {}}`)
	out, err := w.check("-offline")
	refused(t, "a tool", err, "getmikan/radio: the contract has no rules for it")
	if !strings.Contains(out, "getmikan/telegram is not in the repository: its checks are left out") {
		t.Errorf("without the bot: %q", out)
	}
}

// TestBuildHoldsAutoInstall: a grant that is not the ceiling's is not signed.
func TestBuildHoldsAutoInstall(t *testing.T) {
	w := newWorld(t)
	p, err := w.plan("-first")
	if err != nil {
		t.Fatal(err)
	}
	made, err := readTree(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range made.addons {
		if made.addons[i].ref == official.BotRef {
			made.addons[i].auto.Scopes = append(made.addons[i].auto.Scopes, "servers:read")
		}
	}
	c := w.command(nil)
	s, err := c.signers(textOf("catalog"))
	if err != nil {
		t.Fatal(err)
	}
	ds := digests{"yookassa": digest("yookassa", "3.0.0"), "telegram": digest("telegram", "3.0.0")}
	_, _, err = c.makeRelease(made, p, w.prev, s, ds, testCommit)
	refused(t, "more than the ceiling", err, "auto_install gives servers:read")
}

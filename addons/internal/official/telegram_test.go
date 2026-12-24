package official

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
	"github.com/getmikan/marketplace/addons/spec"
)

const botDockerfile = `FROM golang AS build
RUN if go list -deps ./cmd/mikan-telegram | \
    grep -q '^mikan/internal/panel'; then exit 1; fi
`

// mikan is GitHub with the commit of the bot as it should be: in dev, and its check is green.
func mikan() map[string]string {
	const repo = "/repos/Miroshka000/mikan/"
	return map[string]string{
		repo + "compare/" + testCommit + "...dev":  `{"behind_by": 0}`,
		repo + "compare/" + testCommit + "...main": `{"behind_by": 12}`,
		repo + "commits/" + testCommit + "/check-runs": `{"check_runs": [
			{"id": 1, "name": "telegrambot", "status": "completed", "conclusion": "failure", "app": {"slug": "github-actions"}},
			{"id": 2, "name": "telegrambot", "status": "completed", "conclusion": "success", "app": {"slug": "github-actions"}}]}`,
		repo + "contents/internal/panel/app/bot_screens_test.go": `{"type": "file"}`,
		repo + "contents/internal/panel/app/bot_shop_test.go":    `{"type": "file"}`,
	}
}

func fakeGitHub(t *testing.T, answers map[string]string) *github.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := answers[r.URL.Path]
		switch {
		case !ok:
			http.NotFound(w, r)
		case body == "":
			http.Error(w, "down", http.StatusBadGateway)
		default:
			_, _ = io.WriteString(w, body)
		}
	}))
	t.Cleanup(srv.Close)
	c := github.New("", "")
	c.API, c.Waits = srv.URL, nil
	return c
}

// docOf is the doc a build makes for the bot by its ceiling.
func docOf(t *testing.T, ceiling []byte) []byte {
	t.Helper()
	auto, err := trustdoc.AutoInstallOf(BotRef, ceiling)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := json.Marshal(trustdoc.Addon{Ref: BotRef, AutoInstall: auto})
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func officialFile(t *testing.T) string {
	t.Helper()
	body, err := spec.Files.ReadFile(botRules)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func goodBot(t *testing.T, manifest string) Bot {
	t.Helper()
	return Bot{Manifest: filled(t, manifest), Doc: docOf(t, []byte(officialFile(t))), Dockerfile: []byte(botDockerfile), GitHub: fakeGitHub(t, mikan())}
}

func TestBot(t *testing.T) {
	bot := goodBot(t, readText(t, "testdata/telegram.json"))
	if reasons := bot.Check(t.Context()); reasons != nil {
		t.Errorf("%q", reasons)
	}
	bot.GitHub = nil // published already, or a run without the network
	if reasons := bot.Check(t.Context()); reasons != nil {
		t.Errorf("%q", reasons)
	}
}

// TestBotManifestRefused breaks what the list ci says of the manifest alone.
func TestBotManifestRefused(t *testing.T) {
	const holder = `"bot": {"holder": true}`
	template := readText(t, "testdata/telegram.json")
	for name, c := range map[string]struct {
		change []string
		want   string
	}{
		"a wider selector":    {[]string{`"accounts:read", "objects": "subject"`, `"accounts:read", "objects": "all"`}, "ceiling_covers_manifest: accounts:read{all}"},
		"a selector left out": {[]string{`"accounts:act", "objects": "subject"`, `"accounts:act"`}, "ceiling_covers_manifest: accounts:act"},
		"a class of fields":   {[]string{`"accounts:read", "objects": "subject"`, `"accounts:read", "objects": "subject", "fields": ["pii"]`}, "ceiling_covers_manifest: accounts:read{subject, pii} is above"},
		"a limit":             {[]string{`"scope": "bot:notices"`, `"scope": "bot:notices", "limits": {"messages_per_day": 5}`}, "ceiling_covers_manifest: bot:notices: it names limits"},
		"a new scope":         {[]string{`"scope": "service:read"`, `"scope": "servers:read"`}, "ceiling_covers_manifest: servers:read"},
		"another point":       {[]string{holder, `"bot": {"holder": true, "links": ["example.com"]}`}, "ceiling_covers_manifest: contributes bot.links"},
		"egress":              {[]string{`"contributes"`, `"egress": [{"host": "example.com"}], "contributes"`}, "ceiling_covers_manifest: egress to example.com:443"},
		"a secret": {[]string{`"contributes"`, `"secrets": {"token": {"title": {"en": "T"}, "hosts": ["example.com"], "inject": {"header": "X-Key"}}},
			"egress": [{"host": "example.com"}], "contributes"`}, "ceiling_covers_manifest: the secret token"},
		"a host of the form": {[]string{`"contributes"`, `"settings": {"type": "object", "properties": {"api": {"title": {"en": "A"}, "type": "string", "format": "url", "x-mikan-egress": true}}}, "contributes"`},
			"ceiling_covers_manifest: /settings/properties/api opens"},
		"beyond the grant of v2": {[]string{`"scope": "service:read"`, `"scope": "servers:read"`}, "v2_covers_manifest: servers:read"},
		"a scope is optional":    {[]string{`"scope": "bot:notices"`, `"scope": "bot:notices", "optional": true`}, "required_granted: bot:notices"},
		"a scope is gone":        {[]string{`"scope": "catalog:read"`, `"scope": "servers:read"`}, "required_granted: catalog:read"},
		"without the names":      {[]string{`"scope": "users:read", "objects": "subject", "fields": ["pii"]`, `"scope": "users:read", "objects": "subject"`}, "required_granted: users:read{subject, pii}"},
		"an excluded scope":      {[]string{`"scope": "service:read"`, `"scope": "alerts:send"`}, "excluded_absent: alerts:send"},
		"an excluded pattern":    {[]string{`"scope": "service:read"`, `"scope": "events.user:read"`}, "excluded_absent: events.user:read"},
		"not for the community":  {[]string{`"why": {"ru": "Знать, что сейчас продаётся", "en": "Know what is on sale"}`, `"objects": "contacts"`}, "community_rules: /permissions/7/objects"},
		"of another major":       {[]string{`"version": "3.0.0"`, `"version": "4.0.0"`}, "build_from_commit: version 4.0.0"},
		"another image":          {[]string{"getmikan/tool-telegram", "getmikan/telegram"}, "build_from_commit: the image"},
		"another repository":     {[]string{`"repo": "github.com/Miroshka000/mikan"`, `"repo": "github.com/someone/mikan"`}, "build_from_commit: it is built from github.com/someone/mikan"},
	} {
		refused(t, name, goodBot(t, edited(t, template, c.change...)).Check(t.Context()), c.want)
	}
}

func TestBotBuildRefused(t *testing.T) {
	const repo = "/repos/Miroshka000/mikan/"
	checks := repo + "commits/" + testCommit + "/check-runs"
	runs := func(run string) map[string]string { return map[string]string{checks: `{"check_runs": [` + run + `]}`} }
	const green = `{"id": 2, "name": "telegrambot", "status": "completed", "conclusion": "success", "app": {"slug": "github-actions"}}`
	for name, c := range map[string]struct {
		answers map[string]string
		want    string
	}{
		"a commit of a fork":      {map[string]string{repo + "compare/" + testCommit + "...dev": `{"behind_by": 1}`}, "build_from_commit: neither dev nor main"},
		"no word of the history":  {map[string]string{repo + "compare/" + testCommit + "...dev": `{}`}, "build_from_commit: github: "},
		"GitHub is down":          {map[string]string{repo + "compare/" + testCommit + "...dev": ""}, "build_from_commit: github: HTTP 502"},
		"no check":                {runs(""), "stand_screens: the commit has no check telegrambot"},
		"the check of an app":     {runs(strings.Replace(green, "github-actions", "acme", 1)), "stand_screens: the commit has no check"},
		"a check that still runs": {runs(strings.Replace(green, `"completed", "conclusion": "success"`, `"in_progress", "conclusion": null`, 1)), "stand_screens: the check telegrambot of the commit is in_progress"},
		"red since then":          {runs(green + `,` + strings.NewReplacer(`"id": 2`, `"id": 3`, "success", "failure").Replace(green)), "stand_screens: the check telegrambot of the commit is failure"},
		"before the shop":         {map[string]string{repo + "contents/internal/panel/app/bot_shop_test.go": `{"type": "dir"}`}, "stand_screens: the commit has no internal/panel/app/bot_shop_test.go"},
	} {
		answers := mikan()
		for path, body := range c.answers {
			answers[path] = body
		}
		bot := goodBot(t, readText(t, "testdata/telegram.json"))
		bot.GitHub = fakeGitHub(t, answers)
		refused(t, name, bot.Check(t.Context()), c.want)
	}
	for name, file := range map[string]string{
		"no Dockerfile": "",
		"a comment":     "# RUN go list -deps ./cmd/mikan-telegram must have no mikan/internal/panel\nRUN go build ./cmd/mikan-telegram\n",
		"another list":  strings.Replace(botDockerfile, "-deps ", "", 1),
	} {
		bot := goodBot(t, readText(t, "testdata/telegram.json"))
		bot.Dockerfile = []byte(file)
		refused(t, name, bot.Check(t.Context()), "no_panel_imports: ")
	}
}

func TestAutoInstall(t *testing.T) {
	good := string(docOf(t, []byte(officialFile(t))))
	if reasons := CheckAutoInstall([]byte(good)); reasons != nil {
		t.Errorf("%q", reasons)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"more":        {`"bot:holder"`, `"bot:holder","servers:read"`, "auto_install gives servers:read"},
		"less":        {`"bot:holder",`, ``, "auto_install does not give bot:holder"},
		"wider":       {`"objects":"subject","scope":"accounts:act"`, `"objects":"all","scope":"accounts:act"`, "auto_install gives accounts:act{all}"},
		"another key": {`"objects":"subject","scope":"accounts:act"`, `"limits":{},"objects":"subject","scope":"accounts:act"`, "the doc of the bot: json: unknown field"},
		"none":        {good, `{"ref":"getmikan/telegram"}`, "auto_install does not give bot:holder"},
	} {
		doc := edited(t, good, c.old, c.new)
		refused(t, name, CheckAutoInstall([]byte(doc)), c.want)
		bot := goodBot(t, readText(t, "testdata/telegram.json"))
		bot.Doc = []byte(doc)
		refused(t, name, bot.Check(t.Context()), "auto_install_generated: ")
	}
}

// TestRules: a check the contract has and this package does not know stops the catalog, and so does
// one the contract has no more.
func TestRules(t *testing.T) {
	good := officialFile(t)
	for name, c := range map[string]struct{ old, new, want string }{
		"a new check":        {`"id": "stand_screens"`, `"id": "stand_sounds"`, "stand_sounds"},
		"a check is gone":    {`"id": "stand_screens"`, `"id": "excluded_absent"`, "stand_screens"},
		"another format":     {`"format": 1`, `"format": 2`, "the format 2"},
		"a grant of nothing": {`"grant": [`, `"grant": ["nodes",`, "v2.map has no nodes"},
		"a ceiling with more": {`"required": true,
      "scope": "bot:holder"`, `"limits": {"x": 1}, "scope": "bot:holder"`, "unknown field"},
	} {
		_, err := readRules([]byte(edited(t, good, c.old, c.new)))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

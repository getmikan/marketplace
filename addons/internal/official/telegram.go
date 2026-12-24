package official

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/contract"
	"github.com/getmikan/marketplace/addons/internal/github"
)

const (
	// BotRef is the official bot.
	BotRef = "getmikan/telegram"
	// BotRepo is where the bot is built from, a commit of mikan.
	BotRepo = "github.com/Miroshka000/mikan"
)

// What mikan has for the marketplace to go by.
const (
	// botCheckRun is the job of mikan's telegrambot.yml that draws the screens of the bot.
	botCheckRun  = "telegrambot"
	botPackage   = "./cmd/mikan-telegram"
	panelPackage = "mikan/internal/panel"
)

// botBranches are the branches whose commits a reviewer has let in.
var botBranches = []string{"dev", "main"}

// botTests are the tests of the screens and of the shop: without them the check of the commit is
// green and says less than the contract asks.
var botTests = []string{"internal/panel/app/bot_screens_test.go", "internal/panel/app/bot_shop_test.go"}

// Bot is the official bot as the catalog is about to have it.
type Bot struct {
	// Manifest is the one a build makes of the template, its source.commit the commit of mikan.
	Manifest *manifest.Manifest
	// Doc is the doc of the bot in the catalog.
	Doc        []byte
	Dockerfile []byte
	// GitHub answers for the commit. With nil nobody asks: the version is published, and its image
	// was made of a commit that was asked about then, or there is no network.
	GitHub *github.Client
}

// botCheck is a check of the contract by its id there. It gives every reason to refuse the bot.
type botCheck struct {
	id  string
	run func(context.Context, Bot, *rules) []string
}

// botChecks are all the checks this package knows.
var botChecks = []botCheck{
	{"ceiling_covers_manifest", ofManifest(underCeiling)},
	{"v2_covers_manifest", ofManifest(underV2)},
	{"required_granted", ofManifest(hasRequired)},
	{"excluded_absent", ofManifest(hasNoExcluded)},
	{"auto_install_generated", func(_ context.Context, b Bot, r *rules) []string { return r.checkAutoInstall(b.Doc) }},
	{"community_rules", ofManifest(underCommunity)},
	{"no_panel_imports", func(_ context.Context, b Bot, _ *rules) []string { return guardsImports(b.Dockerfile) }},
	{"build_from_commit", builtFromCommit},
	{"stand_screens", drawsScreens},
}

func ofManifest(check func(*manifest.Manifest, *rules) []string) func(context.Context, Bot, *rules) []string {
	return func(_ context.Context, b Bot, r *rules) []string { return check(b.Manifest, r) }
}

// Check runs every check the contract has of the bot and gives the reasons to refuse it, each under
// the id of its check. What GitHub does not answer is one.
func (b Bot) Check(ctx context.Context) []string {
	r, err := loadRules()
	if err != nil {
		return []string{err.Error()}
	}
	var reasons []string
	for _, c := range botChecks {
		for _, reason := range c.run(ctx, b, r) {
			reasons = append(reasons, c.id+": "+reason)
		}
	}
	return reasons
}

// underCeiling holds the manifest to what the panel grants without asking. The admin sees no window
// of consent, so what would stand there besides the scopes is refused as well.
func underCeiling(m *manifest.Manifest, r *rules) []string {
	reasons := beyondPoints(m, r.Addon.Points)
	for _, p := range m.Permissions {
		if !slices.ContainsFunc(r.Ceiling, func(e entry) bool { return e.covers(p) }) {
			reasons = append(reasons, permissionText(p)+" is above the ceiling")
		}
		if len(p.Limits) > 0 || len(p.Refs) > 0 {
			reasons = append(reasons, permissionText(p)+": it names limits or refs, and the ceiling has none")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.Secrets)) {
		reasons = append(reasons, "the secret "+name+": nobody would be asked for it")
	}
	return reasons
}

// beyondPoints is what the manifest makes at other points than those given, and the hosts it opens.
func beyondPoints(m *manifest.Manifest, points []string) []string {
	var reasons []string
	for _, made := range slices.Concat(m.Contributes.Paths, m.Contributes.Unsupported) {
		if !slices.Contains(points, made) {
			reasons = append(reasons, "contributes "+made+", which is not for it")
		}
	}
	for _, host := range egressHosts(m) {
		reasons = append(reasons, "egress to "+host)
	}
	for at, field := range m.Settings.All() {
		if field.Egress || field.Links {
			reasons = append(reasons, at+" opens the hosts somebody enters there")
		}
	}
	return reasons
}

// underV2 holds the scopes to those the admin granted the bot of v2, by what each has become.
func underV2(m *manifest.Manifest, r *rules) []string {
	var granted []entry
	for _, scope := range r.V2.Grant {
		granted = append(granted, r.V2.Map[scope]...)
	}
	var reasons []string
	for _, p := range m.Permissions {
		// An entry that is a name alone says nothing of the objects: these are the ceiling's to hold.
		covered := slices.ContainsFunc(granted, func(e entry) bool {
			return e.covers(p) || e.Scope == p.Scope && len(e.Objects) == 0 && e.hasFields(p)
		})
		if !covered {
			reasons = append(reasons, permissionText(p)+" does not come from the grant of v2")
		}
	}
	return reasons
}

// hasRequired wants what the bot does not work without: an installation that lacks it waits for the
// admin, and nobody has told him.
func hasRequired(m *manifest.Manifest, r *rules) []string {
	var reasons []string
	for _, e := range r.Ceiling {
		asked := slices.ContainsFunc(m.Permissions, func(p manifest.Permission) bool { return !p.Optional && e.askedBy(p) })
		if e.Required && !asked {
			reasons = append(reasons, e.String()+" is required, and the manifest does not ask for it or can do without")
		}
	}
	return reasons
}

func hasNoExcluded(m *manifest.Manifest, r *rules) []string {
	var reasons []string
	for _, p := range m.Permissions {
		for pattern := range r.Excluded {
			if match, _ := path.Match(pattern, p.Scope); match { // rules.valid has checked the pattern
				reasons = append(reasons, p.Scope+" is excluded")
				break
			}
		}
	}
	return reasons
}

// underCommunity holds the bot to the rules of anybody's addon: it lives on the public API alone.
func underCommunity(m *manifest.Manifest, _ *rules) []string {
	var reasons []string
	for _, p := range contract.Check(m, addonauth.TierCommunity) {
		if p.Pointer != "/ref" { // the namespace is the one thing that is its own
			reasons = append(reasons, p.String())
		}
	}
	return reasons
}

// CheckAutoInstall holds the auto_install of the bot's doc to the ceiling of the contract and gives
// what is wrong with it.
func CheckAutoInstall(doc []byte) []string {
	r, err := loadRules()
	if err != nil {
		return []string{err.Error()}
	}
	return r.checkAutoInstall(doc)
}

func (r *rules) checkAutoInstall(doc []byte) []string {
	var bot struct {
		AutoInstall struct {
			Scopes []entry `json:"scopes"`
		} `json:"auto_install"`
	}
	if err := json.Unmarshal(doc, &bot); err != nil {
		return []string{"the doc of the bot: " + err.Error()}
	}
	given, ceiling := texts(bot.AutoInstall.Scopes), texts(r.Ceiling)
	var reasons []string
	for _, e := range given {
		if !slices.Contains(ceiling, e) {
			reasons = append(reasons, "auto_install gives "+e+", which the ceiling does not have")
		}
	}
	for _, e := range ceiling {
		if !slices.Contains(given, e) {
			reasons = append(reasons, "auto_install does not give "+e+" of the ceiling")
		}
	}
	return reasons
}

func texts(entries []entry) []string {
	list := make([]string, len(entries))
	for i, e := range entries {
		list[i] = e.String()
	}
	return list
}

// guardsImports wants the build of the image to look for the panel among what the bot links. The
// source is mikan's, so it is only there that the packages can be listed.
func guardsImports(dockerfile []byte) []string {
	text := strings.ReplaceAll(string(dockerfile), "\\\n", " ")
	for line := range strings.Lines(text) {
		if strings.HasPrefix(line, "RUN ") && strings.Contains(line, "go list ") && strings.Contains(line, "-deps ") &&
			strings.Contains(line, botPackage) && strings.Contains(line, panelPackage) {
			return nil
		}
	}
	return []string{fmt.Sprintf("the Dockerfile has no RUN that looks for %s in go list -deps %s", panelPackage, botPackage)}
}

// builtFromCommit holds the image to a version of the bot's own, made of a commit of mikan that has
// been let into it.
func builtFromCommit(ctx context.Context, b Bot, r *rules) []string {
	m := b.Manifest
	var reasons []string
	if major(m.Version) != strconv.Itoa(r.Addon.Major) {
		reasons = append(reasons, fmt.Sprintf("version %s, want %d.x", m.Version, r.Addon.Major))
	}
	if m.Runtime.Image != r.Addon.Image {
		reasons = append(reasons, fmt.Sprintf("the image is %s, the contract has %s", m.Runtime.Image, r.Addon.Image))
	}
	if m.Source == nil || m.Source.Repo != BotRepo {
		return append(reasons, "it is built from "+sourceRepo(m)+", want "+BotRepo)
	}
	if b.GitHub == nil {
		return reasons
	}
	held, err := b.held(ctx)
	if err != nil {
		return append(reasons, err.Error())
	}
	if !held {
		reasons = append(reasons, fmt.Sprintf("neither %s of mikan has the commit %s", strings.Join(botBranches, " nor "), m.Source.Commit))
	}
	return reasons
}

func (b Bot) held(ctx context.Context) (bool, error) {
	for _, branch := range botBranches {
		if held, err := b.GitHub.Holds(ctx, botRepoName(), branch, b.Manifest.Source.Commit); held || err != nil {
			return held, err
		}
	}
	return false, nil
}

func sourceRepo(m *manifest.Manifest) string {
	if m.Source == nil {
		return "nowhere"
	}
	return m.Source.Repo
}

// botRepoName is the repository as GitHub's API has it.
func botRepoName() string { return strings.TrimPrefix(BotRepo, "github.com/") }

// drawsScreens wants the bot of the commit to have drawn its screens and notices on mikan's stand.
func drawsScreens(ctx context.Context, b Bot, _ *rules) []string {
	if b.GitHub == nil || b.Manifest.Source == nil {
		return nil
	}
	commit := b.Manifest.Source.Commit
	run, err := b.GitHub.LastCheck(ctx, botRepoName(), commit, botCheckRun)
	if err != nil {
		return []string{err.Error()}
	}
	var reasons []string
	switch {
	case run == nil:
		reasons = append(reasons, "the commit has no check "+botCheckRun+": take one that has, or run the workflow of mikan on it")
	case !run.Passed():
		reasons = append(reasons, fmt.Sprintf("the check %s of the commit is %s", botCheckRun, run.State()))
	}
	for _, file := range botTests {
		has, err := b.GitHub.HasFile(ctx, botRepoName(), commit, file)
		if err != nil {
			return append(reasons, err.Error())
		}
		if !has {
			reasons = append(reasons, "the commit has no "+file)
		}
	}
	return reasons
}

package registry

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// GitHub takes a body of 65536 characters. The manifest itself is among the files of the pull
// request, so what is cut here is there.
const (
	itemsMax = 50
	lineMax  = 300
	wordsMax = 24_000
	logMax   = 2000 // of a line of the log
)

// Line is a text of somebody's in one line of a log: without line breaks and characters that do not
// show, and with nothing the runner of a workflow would take for a command.
func Line(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsGraphic(r) || unicode.IsSpace(r) }), " ")
	return strings.ReplaceAll(clip(s, logMax), "##[", "# #[")
}

// Code is a text of somebody's as Markdown code: a link, a picture or a name in it stays text.
func Code(s string) string {
	return "`" + strings.ReplaceAll(clip(Line(s), lineMax), "`", "'") + "`"
}

func clip(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

// reviewBody is what a maintainer reads of a release: whose it is, why it waits for him, what the
// addon asks for, and the words of its author.
func (t *Tree) reviewBody(src *Source, why []string) string {
	m := src.Manifest
	var b strings.Builder
	fmt.Fprintf(&b, "Repository: https://%s, id %d\n", src.Repo.Name(), src.Repo.ID)
	fmt.Fprintf(&b, "Addon: %s, version %s\n", Code(m.Ref), Code(m.Version))
	fmt.Fprintf(&b, "Publisher: %s, account %d, key %s\n", Code(trustdoc.Namespace(m.Ref)), src.Repo.Owner.ID, Code(fingerprint(src.Key)))
	fmt.Fprintf(&b, "Image: %s\n", Code(m.Runtime.Image+"@"+m.Runtime.Digest))
	writeList(&b, "Why a review", why)
	writeList(&b, "All it asks for", asks(m))
	b.WriteString("\nThe author's own words:\n\n")
	b.WriteString(words(m))
	b.WriteString("\nBefore merging:\n" +
		"- [ ] the repository is the author's own work, not a copy of someone else's addon\n" +
		"- [ ] the image is built from this repository (a workflow in it pushes it)\n" +
		"- [ ] what it asks for fits what the addon says it does\n" +
		"- [ ] a new key was announced by the author himself, by another way than this release\n" +
		"\nmikan lists community addons and does not vouch for them: merging is not a review of the code.\n")
	return b.String()
}

func writeList(b *strings.Builder, title string, items []string) {
	fmt.Fprintf(b, "\n%s:\n", title)
	for i, item := range items {
		if i == itemsMax {
			fmt.Fprintf(b, "- and %d more, see the manifest\n", len(items)-itemsMax)
			break
		}
		fmt.Fprintf(b, "- %s\n", Code(item))
	}
	if len(items) == 0 {
		b.WriteString("- nothing\n")
	}
}

// asks is what the manifest asks for, by its scopes, hosts and points.
func asks(m *manifest.Manifest) []string {
	var items []string
	for _, p := range m.Permissions {
		item := "scope " + p.Scope
		if p.Objects != "" {
			item += " with objects " + p.Objects
		}
		if len(p.Refs) > 0 {
			item += " of " + strings.Join(p.Refs, ", ")
		}
		if len(p.Fields) > 0 {
			item += " with fields " + strings.Join(p.Fields, ", ")
		}
		for _, name := range slices.Sorted(maps.Keys(p.Limits)) {
			item += fmt.Sprintf(", %s %s", name, limitText(p.Limits[name]))
		}
		if p.Optional {
			item += ", optional"
		}
		items = append(items, item)
	}
	for _, rule := range m.Egress {
		items = append(items, fmt.Sprintf("egress to %s, ports %v", rule.Host, rule.Ports))
	}
	for _, point := range slices.Concat(m.Contributes.Paths, m.Contributes.Unsupported) {
		items = append(items, "contributes "+point)
	}
	return items
}

func limitText(l manifest.Limit) string {
	if l.Size != "" {
		return l.Size
	}
	return strconv.FormatInt(l.N, 10)
}

// words are the texts of the author as an indented block of code, a line for each, so that nothing in
// them can end it. strconv.Quote shows what does not show by itself, such as the characters that turn
// the direction of a text.
func words(m *manifest.Manifest) string {
	var b strings.Builder
	say := func(what string, texts manifest.Text) {
		for _, lang := range slices.Sorted(maps.Keys(texts)) {
			fmt.Fprintf(&b, "    %s (%s): %s\n", what, lang, strconv.Quote(texts[lang]))
		}
	}
	say("name", m.Name)
	say("description", m.Description)
	for _, p := range m.Permissions {
		say("why "+p.Scope, p.Why)
	}
	return strings.TrimSuffix(clip(b.String(), wordsMax), "\n") + "\n"
}

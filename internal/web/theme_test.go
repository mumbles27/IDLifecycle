package web

import (
	"fmt"
	"io/fs"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	paletteSelector = `[data-palette="%s"]`
	darkSuffix      = `[data-theme="dark"]`
)

var (
	cssBlockRe   = regexp.MustCompile(`(?s)([^{}]+?)\s*\{([^{}]*)\}`)
	cssTokenRe   = regexp.MustCompile(`(--[a-z0-9-]+):\s*([^;]+);`)
	cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssColourRe  = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color-mix)\(`)
	jsPaletteRe  = regexp.MustCompile(`\{ id: '([a-z]+)', label: '[^']+' \}`)
	cssPaletteRe = regexp.MustCompile(`\[data-palette="([a-z]+)"\]`)
)

// staticText returns an embedded UI file.
func staticText(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(content, "static/"+name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// themeCSS splits app.css at its first ordinary rule: the token blocks above it, the rules that use them below.
func themeCSS(t *testing.T) (tokens map[string]map[string]string, rules string) {
	t.Helper()
	css := cssCommentRe.ReplaceAllString(staticText(t, "app.css"), "")
	head, rest, ok := strings.Cut(css, "* {\n  box-sizing")
	if !ok {
		t.Fatal("app.css: no universal rule after the tokens")
	}
	tokens = map[string]map[string]string{}
	for _, m := range cssBlockRe.FindAllStringSubmatch(head, -1) {
		block := map[string]string{}
		for _, d := range cssTokenRe.FindAllStringSubmatch(m[2], -1) {
			block[d[1]] = strings.TrimSpace(d[2])
		}
		tokens[strings.Join(strings.Fields(m[1]), " ")] = block
	}
	return tokens, rest
}

// resolve applies the blocks in the order the cascade does for <html data-theme data-palette>.
func resolve(t *testing.T, tokens map[string]map[string]string, palette string, dark bool) map[string]string {
	t.Helper()
	sel := fmt.Sprintf(paletteSelector, palette)
	order := []string{`:root, ` + fmt.Sprintf(paletteSelector, "default"), ":root"}
	if dark {
		order = append(order, darkSuffix, ":root"+darkSuffix)
	}
	if palette != "default" {
		order = append(order, sel)
		if dark {
			order = append(order, sel+darkSuffix)
		}
	}
	out := map[string]string{}
	for _, name := range order {
		block, ok := tokens[name]
		if !ok {
			t.Fatalf("app.css: no token block %q", name)
		}
		maps.Copy(out, block)
	}
	return out
}

func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	if len(hex) != 7 || hex[0] != '#' {
		t.Fatalf("not a #rrggbb colour: %q", hex)
	}
	var lin [3]float64
	for i := range lin {
		v, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		s := float64(v) / 255
		if s <= 0.03928 {
			lin[i] = s / 12.92
		} else {
			lin[i] = math.Pow((s+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*lin[0] + 0.7152*lin[1] + 0.0722*lin[2]
}

func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	la, lb := luminance(t, a), luminance(t, b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

// Every pair of tokens the UI puts on top of each other, at WCAG AA: 4.5 for text, 3 for focus rings and the outlines
// of controls.
func TestThemeContrast(t *testing.T) {
	const text, ui = 4.5, 3.0
	pairs := []struct {
		fg, bg string
		min    float64
	}{
		{"--text", "--bg", text},
		{"--text", "--surface", text},
		{"--text", "--surface-2", text},
		{"--text", "--accent-soft", text},
		{"--text", "--code-bg", text},
		{"--muted", "--bg", text},
		{"--muted", "--surface", text},
		{"--muted", "--surface-2", text},
		{"--muted", "--accent-soft", text},
		{"--muted", "--code-bg", text},
		{"--accent", "--bg", text},
		{"--accent", "--surface", text},
		{"--accent", "--surface-2", text},
		{"--accent", "--accent-soft", text},
		{"--accent-text", "--accent", text},
		{"--topbar-text", "--topbar-bg", text},
		{"--danger", "--surface", text},
		{"--danger", "--surface-2", text},
		{"--danger-text", "--danger", text},
		{"--warn-text", "--warn-bg", text},
		{"--ok-text", "--ok-bg", text},
		{"--err-text", "--err-bg", text},
		{"--info-text", "--info-bg", text},
		{"--special-text", "--special-bg", text},
		{"--dry-text", "--dry-bg", text},
		{"--dry-text", "--dry-bg-2", text},
		{"--live-text", "--live-bg", text},
		{"--badge-text", "--badge-bg", text},
		{"--focus", "--surface", ui},
		{"--focus", "--bg", ui},
		{"--border-strong", "--surface", ui},
	}
	tokens, _ := themeCSS(t)
	for _, palette := range jsPalettes(t) {
		for _, dark := range []bool{false, true} {
			colours := resolve(t, tokens, palette, dark)
			for _, p := range pairs {
				if got := contrast(t, colours[p.fg], colours[p.bg]); got < p.min {
					t.Errorf("%s (dark %v): %s %s on %s %s is %.2f:1, want %.1f:1", palette, dark, p.fg, colours[p.fg], p.bg, colours[p.bg], got, p.min)
				}
			}
		}
	}
}

// theme-boot.js runs before the modules load, so it repeats the storage keys of theme.js.
func TestThemeBootKeys(t *testing.T) {
	boot, theme := staticText(t, "theme-boot.js"), staticText(t, "theme.js")
	for _, key := range []string{"'idl.theme'", "'idl.palette'"} {
		if !strings.Contains(boot, key) || !strings.Contains(theme, key) {
			t.Errorf("%s must be in both theme-boot.js and theme.js", key)
		}
	}
}

func jsPalettes(t *testing.T) []string {
	t.Helper()
	_, list, ok := strings.Cut(staticText(t, "theme.js"), "export const PALETTES = [")
	if !ok {
		t.Fatal("theme.js: no PALETTES")
	}
	list, _, _ = strings.Cut(list, "];")
	var ids []string
	for _, m := range jsPaletteRe.FindAllStringSubmatch(list, -1) {
		ids = append(ids, m[1])
	}
	if len(ids) < 2 {
		t.Fatalf("theme.js: palettes %v", ids)
	}
	return ids
}

// A palette has to be complete in both themes, or the other theme's colours show through, and it must leave the status
// colours alone: they mean the same thing in every palette.
func TestThemeTokens(t *testing.T) {
	tokens, rules := themeCSS(t)

	base := tokens[`:root, `+fmt.Sprintf(paletteSelector, "default")]
	delete(base, "color-scheme")
	want := slices.Sorted(maps.Keys(base))
	if len(want) == 0 {
		t.Fatal("no base tokens")
	}

	css := map[string]bool{}
	for sel := range tokens {
		for _, m := range cssPaletteRe.FindAllStringSubmatch(sel, -1) {
			css[m[1]] = true
		}
	}
	ids := jsPalettes(t)
	if got := slices.Sorted(maps.Keys(css)); !slices.Equal(got, slices.Sorted(slices.Values(ids))) {
		t.Errorf("palettes in app.css %v, in theme.js %v", got, ids)
	}

	for _, id := range ids {
		if id == "default" {
			continue
		}
		light := fmt.Sprintf(paletteSelector, id)
		for _, sel := range []string{light, light + darkSuffix} {
			if got := slices.Sorted(maps.Keys(tokens[sel])); !slices.Equal(got, want) {
				t.Errorf("%s sets %v, want exactly %v", sel, got, want)
			}
		}
	}
	if got := slices.Sorted(maps.Keys(tokens[darkSuffix])); !slices.Equal(got, want) {
		t.Errorf("%s sets %v, want exactly %v", darkSuffix, got, want)
	}

	if m := cssColourRe.FindString(rules); m != "" {
		t.Errorf("app.css has the colour value %q below the tokens: add a token so that every theme can set it", m)
	}
}

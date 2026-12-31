package dynacat

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func newEditorTestApp(t *testing.T, files map[string]string) (*application, string) {
	t.Helper()

	dir := t.TempDir()
	for name, contents := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	app := &application{configPath: filepath.Join(dir, "dynacat.yml"), EditorEnabled: true}
	app.Config = *loadEditorTestConfig(t, app.configPath)
	app.Config.Server.AllowEditing = true
	return app, dir
}

func loadEditorTestConfig(t *testing.T, path string) *config {
	t.Helper()

	merged, _, err := parseYAMLIncludes(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := newConfigFromYAML(merged)
	if err != nil {
		t.Fatalf("config does not load: %v", err)
	}
	return c
}

func TestEditorKeepsIndentationOfIncludedPages(t *testing.T) {
	const page = `- name: NAME
  columns:
    - size: full
      widgets:
        - type: html
          source: |
            <div>
              <p>one</p>

              <p>two</p>
            </div>
`
	indent := func(s, prefix string) string {
		return prefixStringLines(prefix, s)
	}
	home := strings.Replace(page, "NAME", "Home", 1)
	server := strings.Replace(page, "NAME", "Server", 1)

	tests := map[string]struct{ home, server, prefix string }{
		"not indented":              {home, server, ""},
		"indented":                  {indent(home, "  "), indent(server, "  "), "  "},
		"indented by four":          {indent(home, "    "), indent(server, "    "), "    "},
		"comment before the indent": {"# Home page\n" + indent(home, "  "), indent(server, "  "), "  "},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			app, dir := newEditorTestApp(t, map[string]string{
				"dynacat.yml":      "pages:\n  - $include: pages/home.yml\n  - $include: pages/server.yml\n",
				"pages/home.yml":   test.home,
				"pages/server.yml": test.server,
			})

			// Saved twice, so indentation that grows on every save is caught too.
			for _, title := range []string{"First", "Second"} {
				err := app.applyEditorMutation(nil, editorMutation{
					Op: "editWidget", Path: []int{0, 0}, Fields: map[string]any{"title": title},
				})
				if err != nil {
					t.Fatalf("saving failed: %v", err)
				}
			}

			saved, err := os.ReadFile(filepath.Join(dir, "pages", "home.yml"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains("\n"+string(saved), "\n"+test.prefix+"- name: Home\n") {
				t.Errorf("indentation was not kept:\n%s", saved)
			}
			if !strings.Contains(string(saved), "title: Second") {
				t.Errorf("change was not saved:\n%s", saved)
			}

			reloaded := loadEditorTestConfig(t, app.configPath)
			if len(reloaded.Pages) != 2 {
				t.Fatalf("got %d pages, want 2", len(reloaded.Pages))
			}
			source := reloaded.Pages[0].Columns[0].Widgets[0].(*htmlWidget).Source
			if want := "<div>\n  <p>one</p>\n\n  <p>two</p>\n</div>\n"; string(source) != want {
				t.Errorf("widget source changed: got %q, want %q", source, want)
			}
		})
	}
}

func TestEditorAddsPageNextToIndentedPages(t *testing.T) {
	const page = "  - name: NAME\n    columns:\n      - size: full\n        widgets:\n          - type: clock\n"

	tests := map[string]string{
		"list of includes":  "pages:\n  - $include: home.yml\n  - $include: server.yml\n",
		"block of includes": "pages:\n  $include: home.yml\n  $include: server.yml\n",
	}

	t.Setenv("EDITOR_SEPARATE_PAGE_FILES", "true")

	for name, main := range tests {
		t.Run(name, func(t *testing.T) {
			app, dir := newEditorTestApp(t, map[string]string{
				"dynacat.yml": main,
				"home.yml":    strings.Replace(page, "NAME", "Home", 1),
				"server.yml":  strings.Replace(page, "NAME", "Server", 1),
			})

			if err := app.applyEditorMutation(nil, editorMutation{Op: "addPage", Title: "Media"}); err != nil {
				t.Fatalf("adding a page failed: %v", err)
			}

			added, err := os.ReadFile(filepath.Join(dir, "media.yml"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(string(added), "  - name: Media\n") {
				t.Errorf("new page does not match its siblings:\n%s", added)
			}
			if pages := loadEditorTestConfig(t, app.configPath).Pages; len(pages) != 3 || pages[2].Title != "Media" {
				t.Errorf("new page is missing from the config: %d pages", len(pages))
			}
		})
	}
}

// An anchor or tag may sit further right than the list it belongs to, and the parser reports its column for the list.
func TestEditorIgnoresIndentationOfRootAnchor(t *testing.T) {
	const page = "- name: NAME\n  columns:\n    - size: full\n      widgets:\n        - type: clock\n"

	for _, property := range []string{"&group", "!!seq"} {
		t.Run(property, func(t *testing.T) {
			t.Setenv("EDITOR_SEPARATE_PAGE_FILES", "true")
			app, _ := newEditorTestApp(t, map[string]string{
				"dynacat.yml": "pages:\n  - $include: home.yml\n  - $include: server.yml\n",
				"home.yml":    "  " + property + "\n" + strings.Replace(page, "NAME", "Home", 1),
				"server.yml":  strings.Replace(page, "NAME", "Server", 1),
			})

			if err := app.applyEditorMutation(nil, editorMutation{Op: "addPage", Title: "Media"}); err != nil {
				t.Errorf("adding a page failed: %v", err)
			}
			err := app.applyEditorMutation(nil, editorMutation{
				Op: "editWidget", Path: []int{0, 0}, Fields: map[string]any{"title": "Changed"},
			})
			if err != nil {
				t.Errorf("saving failed: %v", err)
			}
			loadEditorTestConfig(t, app.configPath)
		})
	}
}

// Moving a widget rewrites both pages, so it only works if both keep the indentation they share.
func TestEditorKeepsIndentationBelowRootAnchor(t *testing.T) {
	const page = "  - name: NAME\n    columns:\n      - size: full\n        widgets:\n          - type: clock\n          - type: clock\n"

	mutations := map[string]editorMutation{
		"edit widget":  {Op: "editWidget", Path: []int{0, 0}, Fields: map[string]any{"title": "Changed"}},
		"move to page": {Op: "moveWidgetToPage", Path: []int{0, 0}, ToPage: 1},
		"add page":     {Op: "addPage", Title: "Media"},
	}
	properties := map[string]struct{ pages, home string }{
		"anchor":                   {"", "  &group\n"},
		"tag":                      {"", "    !!seq\n"},
		"anchor, tag and comments": {"", " &group !!seq # one\n\n    # - two\n"},
		"anchor in the main file":  {" &pages", ""},
	}

	for propertyName, property := range properties {
		for name, mutation := range mutations {
			t.Run(propertyName+"/"+name, func(t *testing.T) {
				t.Setenv("EDITOR_SEPARATE_PAGE_FILES", "true")
				app, dir := newEditorTestApp(t, map[string]string{
					"dynacat.yml": "pages:" + property.pages + "\n  - $include: home.yml\n  - $include: server.yml\n",
					"home.yml":    property.home + strings.Replace(page, "NAME", "Home", 1),
					"server.yml":  strings.Replace(page, "NAME", "Server", 1),
				})

				for range 2 {
					if err := app.applyEditorMutation(nil, mutation); err != nil {
						t.Fatalf("saving failed: %v", err)
					}
					app.Config = *loadEditorTestConfig(t, app.configPath)
					app.Config.Server.AllowEditing = true
				}

				saved, err := os.ReadFile(filepath.Join(dir, "home.yml"))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains("\n"+string(saved), "\n  - name: Home") {
					t.Errorf("indentation was not kept:\n%s", saved)
				}
			})
		}
	}
}

func TestEditorSavesWidgetsNextToIndentedWidgetFile(t *testing.T) {
	const page = "- name: Home\n  columns:\n    - size: full\n      widgets:\n        - $include: w1.yml\n"

	tests := map[string]editorMutation{
		"add before": {Op: "addWidget", Path: []int{0, 0}, WidgetType: "clock"},
		"add after":  {Op: "addWidget", Path: []int{0, 1}, WidgetType: "clock"},
		"duplicate":  {Op: "duplicateWidget", Path: []int{0, 0}},
	}

	for name, mutation := range tests {
		t.Run(name, func(t *testing.T) {
			app, _ := newEditorTestApp(t, map[string]string{
				"dynacat.yml": "pages:\n  - $include: home.yml\n",
				"home.yml":    page,
				"w1.yml":      "  - type: clock\n    title: One\n",
			})

			if err := app.applyEditorMutation(nil, mutation); err != nil {
				t.Fatalf("saving failed: %v", err)
			}
			if widgets := loadEditorTestConfig(t, app.configPath).Pages[0].Columns[0].Widgets; len(widgets) != 2 {
				t.Errorf("got %d widgets, want 2", len(widgets))
			}
		})
	}
}

func TestIndentLinesKeepsWhitespaceOnlyContent(t *testing.T) {
	got := string(indentLines([]byte("a: |\n  x\n     \n\n  y\n"), 2))
	if want := "  a: |\n    x\n       \n\n    y\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestEditorMovesWidgetsBetweenIncludedFiles(t *testing.T) {
	names := []string{"One", "Two", "Three"}

	for from := range names {
		for to := range len(names) + 1 {
			if to == from {
				continue
			}
			t.Run(fmt.Sprintf("%d to %d", from, to), func(t *testing.T) {
				files := map[string]string{
					"dynacat.yml": "pages:\n  - name: Home\n    columns:\n      - size: full\n        widgets:\n",
				}
				for _, name := range names {
					files["dynacat.yml"] += "          - $include: " + name + ".yml\n"
					files[name+".yml"] = "- type: clock\n  title: " + name + "\n"
				}
				app, _ := newEditorTestApp(t, files)

				err := app.applyEditorMutation(nil, editorMutation{Op: "moveWidget", Path: []int{0, from}, ToPath: []int{0, to}})
				if err != nil {
					t.Fatalf("moving failed: %v", err)
				}

				want := slices.Delete(slices.Clone(names), from, from+1)
				want = slices.Insert(want, ternary(to > from, to-1, to), names[from])
				var got []string
				for _, w := range loadEditorTestConfig(t, app.configPath).Pages[0].Columns[0].Widgets {
					got = append(got, string(w.(*clockWidget).Title))
				}
				if !slices.Equal(got, want) {
					t.Errorf("got %v, want %v", got, want)
				}
			})
		}
	}
}

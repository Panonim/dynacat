package dynacat

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"gopkg.in/yaml.v3"
)

var editorConfigWarnOnce sync.Once

// editorEnabledFromEnv reports whether the web UI editor is available at all.
func editorEnabledFromEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ENABLE_EDITOR"))) {
	case "false", "0", "f", "no", "off":
		return false
	}
	return true
}

// editorRequiresLoginFromEnv reads EDITOR_REQUIRE_LOGIN, which defaults to true; set reports whether it was given.
func editorRequiresLoginFromEnv() (required bool, set bool) {
	v, set := os.LookupEnv("EDITOR_REQUIRE_LOGIN")
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "false", "0", "f", "no", "off":
		return false, set
	}
	return true, set
}

func (a *application) setupEditorLoginRequirement() {
	required, set := editorRequiresLoginFromEnv()
	if !a.EditorEnabled {
		return
	}
	if !a.AnyAuthEnabled() {
		if set {
			slog.Warn("EDITOR_REQUIRE_LOGIN is ignored because no authentication is configured")
		}
		return
	}

	a.EditorRequiresLogin = required
}

func warnAboutIgnoredEditorConfig(c *config) {
	var ignored []string

	if c.Server.AllowEditing {
		ignored = append(ignored, "server.allow-editing")
	}
	if len(c.Server.EditingUsers) > 0 {
		ignored = append(ignored, "server.editing-users")
	}
	if len(c.Server.EditingGroups) > 0 {
		ignored = append(ignored, "server.editing-groups")
	}
	for username, u := range c.Auth.Users {
		if u != nil && len(u.RestrictEditing) > 0 {
			ignored = append(ignored, fmt.Sprintf("auth.users.%s.restrict-editing", username))
		}
	}
	if len(ignored) == 0 {
		return
	}

	slices.Sort(ignored)
	editorConfigWarnOnce.Do(func() {
		slog.Warn("Editor is disabled through ENABLE_EDITOR, editor-specific configuration is ignored",
			"settings", strings.Join(ignored, ", "))
	})
}

var editorWarnedAboutExposure bool

func (a *application) warnAboutEditorExposure() {
	warnOnce(
		a.EditorEnabled && a.Config.Server.AllowEditing && !a.RequiresAuth && !a.EditorRequiresLogin,
		&editorWarnedAboutExposure,
		"The web UI editor is enabled without authentication. Anyone who can reach this server can rewrite your config. Set server.allow-editing to false or configure auth.",
	)
}

type editorConfigView struct {
	Pages        []editorPageView   `json:"pages"`
	Theme        map[string]string  `json:"theme"`
	Branding     map[string]string  `json:"branding"`
	ThemePresets []editorPresetView `json:"themePresets"`
	MainWritable bool               `json:"mainWritable"`
}

type editorPresetView struct {
	Key    string            `json:"key"`
	Values map[string]string `json:"values"`
}

type editorPageView struct {
	Title               string             `json:"title"`
	Slug                string             `json:"slug"`
	Width               string             `json:"width"`
	File                string             `json:"file"`
	Writable            bool               `json:"writable"`
	Options             map[string]string  `json:"options"`
	Columns             []editorColumnView `json:"columns"`
	InheritedBackground string             `json:"inheritedBackground,omitempty"`
}

type editorColumnView struct {
	Size    string             `json:"size"`
	Widgets []editorWidgetView `json:"widgets"`
}

type editorWidgetView struct {
	Type       string             `json:"type"`
	Title      string             `json:"title"`
	Values     map[string]string  `json:"values"`
	Structured map[string]any     `json:"structured,omitempty"`
	Widgets    []editorWidgetView `json:"widgets,omitempty"`
}

type editorMutation struct {
	Op         string            `json:"op"`
	Page       int               `json:"page"`
	ToPage     int               `json:"toPage"`
	Column     int               `json:"column"`
	Index      int               `json:"index"`
	Path       []int             `json:"path"`
	ToPath     []int             `json:"toPath"`
	Size       string            `json:"size"`
	WidgetType string            `json:"widgetType"`
	Fields     map[string]any    `json:"fields"`
	RawFields  map[string]string `json:"rawFields"`
	Title      string            `json:"title"`
	Layout     []string          `json:"layout"`
	Theme      map[string]any    `json:"theme"`
	Branding   map[string]any    `json:"branding"`
	PresetKey  string            `json:"presetKey"`
}

type editorPermissionError struct {
	path string
	err  error
}

func (e *editorPermissionError) Error() string {
	msg := fmt.Sprintf("cannot write %s: the config directory is read only or lacks write permission", filepath.Base(e.path))
	if hint := ownershipHint(e.err); hint != "" {
		msg += ", " + hint
	}
	return msg
}

type editorDisabledError struct{}

func (e *editorDisabledError) Error() string {
	return "editing this page through the web UI is disabled"
}

// userRestrictEditing returns user's restrict-editing slugs. Only password-based users
// can have them, since OIDC users have no auth.users entry.
func (a *application) userRestrictEditing(user *authenticatedUser) []string {
	if user == nil {
		return nil
	}
	if u := a.Config.Auth.Users[user.Username]; u != nil {
		return u.RestrictEditing
	}
	return nil
}

// EditingAllowedForPage reports whether user may edit page p (restrict-editing/allow-editing rules).
func (a *application) EditingAllowedForPage(user *authenticatedUser, p *page) bool {
	if !a.EditorEnabled {
		return false
	}
	if p == nil || !a.canUserAccessPage(user, p) {
		return false
	}
	if restrict := a.userRestrictEditing(user); len(restrict) > 0 {
		return slices.Contains(restrict, p.Slug)
	}
	return a.Config.Server.AllowEditing
}

// UserAllowedToEdit reports whether user may use the web UI editor at all (editing-users/editing-groups).
// Password-based users have no groups, so editing-groups only ever matches OIDC users.
func (a *application) UserAllowedToEdit(user *authenticatedUser) bool {
	if !a.EditorEnabled || (a.EditorRequiresLogin && user == nil) {
		return false
	}
	users := a.Config.Server.EditingUsers
	groups := a.Config.Server.EditingGroups
	if len(users) == 0 && len(groups) == 0 {
		return true
	}
	if user == nil {
		return false
	}
	if slices.Contains(users, user.Username) {
		return true
	}
	for _, group := range groups {
		if slices.Contains(user.Groups, group) {
			return true
		}
	}
	return false
}

// Whether the user can edit anything at all. restrict-editing users keep their pages even
// when allow-editing is off, which is how EditingAllowedForPage treats them.
func (a *application) userCanEditAnything(user *authenticatedUser) bool {
	if !a.UserAllowedToEdit(user) {
		return false
	}

	return a.Config.Server.AllowEditing || len(a.userRestrictEditing(user)) > 0
}

func isWriteBlockedError(err error) bool {
	return os.IsPermission(err) || errors.Is(err, syscall.EROFS)
}

// ownershipHint explains how to fix a permission error caused by file ownership, empty when chown would not help.
func ownershipHint(err error) string {
	uid, gid := os.Getuid(), os.Getgid()
	if !os.IsPermission(err) || uid <= 0 {
		return ""
	}
	return fmt.Sprintf("dynacat runs as %d:%d, run chown -R %d:%d on the mounted config and assets folders or set PUID/PGID instead of user", uid, gid, uid, gid)
}

// warnIfDirNotWritable logs at startup when dir exists but cannot be written to.
func warnIfDirNotWritable(dir string) {
	f, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		if isWriteBlockedError(err) {
			slog.Warn("Directory is not writable, the UI editor and caches cannot save to it", "dir", dir, "hint", ownershipHint(err))
		}
		return
	}
	f.Close()
	os.Remove(f.Name())
}

type editorValidationError struct {
	err   error
	field string
}

func (e *editorValidationError) Error() string { return e.err.Error() }

func (a *application) buildEditorConfigView(user *authenticatedUser) (editorConfigView, error) {
	mainPath := a.configPath
	mainDoc, err := loadYAMLDocument(mainPath)
	if err != nil {
		return editorConfigView{}, err
	}

	docs := newEditorDocs()
	docs.track(mainPath, mainDoc)

	slots := expandPageSlots(mainDoc, mainPath, docs)
	if len(slots) == 0 {
		return editorConfigView{}, fmt.Errorf("pages must be a list of pages or include directives")
	}
	if len(slots) != len(a.Config.Pages) {
		slog.Warn("Editor found a different number of pages than the loaded config",
			"editor", len(slots), "config", len(a.Config.Pages))
	}

	view := editorConfigView{}
	for i, slot := range slots {
		configPage := a.configPageForSlot(slot, i)

		// Slots keep their positions for mutation indices, and ones that aren't editable or don't
		// match a loaded page (mutations reject those too) stay empty so raw values never leak.
		if configPage == nil || !a.EditingAllowedForPage(user, configPage) {
			view.Pages = append(view.Pages, editorPageView{Options: map[string]string{}})
			continue
		}

		pv := pageNodeToView(slot.node, slot.path, docs)
		pv.Slug = configPage.Slug
		pv.Title = configPage.Title
		if configPage.PageBackground == "" {
			pv.InheritedBackground = a.globalBackground
		}
		view.Pages = append(view.Pages, pv)
	}

	root := documentRoot(mainDoc)
	view.Theme = sectionToStringMap(root, "theme")
	view.Branding = sectionToStringMap(root, "branding")
	view.ThemePresets = presetsToViews(root)
	view.MainWritable = pathWritable(mainPath)

	return view, nil
}

func sectionToStringMap(root *yaml.Node, key string) map[string]string {
	out := map[string]string{}
	section := getMappingValue(root, key)
	if section == nil || section.Kind != yaml.MappingNode {
		return out
	}
	for i := 0; i+1 < len(section.Content); i += 2 {
		if v := section.Content[i+1]; v.Kind == yaml.ScalarNode {
			out[section.Content[i].Value] = v.Value
		}
	}
	return out
}

func presetsToViews(root *yaml.Node) []editorPresetView {
	out := []editorPresetView{}
	theme := getMappingValue(root, "theme")
	if theme == nil {
		return out
	}
	presets := getMappingValue(theme, "presets")
	if presets == nil || presets.Kind != yaml.MappingNode {
		return out
	}
	for i := 0; i+1 < len(presets.Content); i += 2 {
		keyNode, valNode := presets.Content[i], presets.Content[i+1]
		if valNode.Kind != yaml.MappingNode {
			continue
		}
		vals := map[string]string{}
		for j := 0; j+1 < len(valNode.Content); j += 2 {
			if s := valNode.Content[j+1]; s.Kind == yaml.ScalarNode {
				vals[valNode.Content[j].Value] = s.Value
			}
		}
		out = append(out, editorPresetView{Key: keyNode.Value, Values: vals})
	}
	return out
}

func pageNodeToView(pageNode *yaml.Node, path string, docs *editorDocs) editorPageView {
	pv := editorPageView{
		Title:    scalarValue(getMappingValue(pageNode, "name")),
		Slug:     scalarValue(getMappingValue(pageNode, "slug")),
		Width:    scalarValue(getMappingValue(pageNode, "width")),
		File:     filepath.Base(path),
		Writable: pathWritable(path),
		Options:  map[string]string{},
	}

	for i := 0; i+1 < len(pageNode.Content); i += 2 {
		if v := pageNode.Content[i+1]; v.Kind == yaml.ScalarNode {
			value := v.Value
			// The editor compares bools in lowercase.
			if v.ShortTag() == "!!bool" {
				value = strings.ToLower(value)
			}
			pv.Options[pageNode.Content[i].Value] = value
		}
	}

	columns := getMappingValue(pageNode, "columns")
	if columns == nil {
		return pv
	}

	for _, col := range expandWidgetSlots(columns, path, docs, 0) {
		cv := editorColumnView{Size: scalarValue(getMappingValue(col.node, "size"))}
		if widgets := getMappingValue(col.node, "widgets"); widgets != nil {
			for _, slot := range expandWidgetSlots(widgets, col.ownerPath, docs, 0) {
				cv.Widgets = append(cv.Widgets, widgetNodeToView(slot.node, slot.ownerPath, docs))
			}
		}
		pv.Columns = append(pv.Columns, cv)
	}

	return pv
}

func widgetNodeToView(w *yaml.Node, ownerPath string, docs *editorDocs) editorWidgetView {
	wv := editorWidgetView{Values: map[string]string{}}
	for i := 0; i+1 < len(w.Content); i += 2 {
		key, val := w.Content[i].Value, w.Content[i+1]
		switch key {
		case "type":
			wv.Type = val.Value
		case "widgets":
			if val.Kind == yaml.SequenceNode {
				for _, slot := range expandWidgetSlots(val, ownerPath, docs, 0) {
					wv.Widgets = append(wv.Widgets, widgetNodeToView(slot.node, slot.ownerPath, docs))
				}
			}
		case "title":
			wv.Title = val.Value
			wv.Values[key] = nodeToText(val)
		default:
			wv.Values[key] = nodeToText(val)
		}

		if key != "widgets" && val.Kind == yaml.SequenceNode {
			var decoded []any
			if err := val.Decode(&decoded); err == nil {
				if wv.Structured == nil {
					wv.Structured = map[string]any{}
				}
				wv.Structured[key] = decoded
			}
		}
	}
	return wv
}

func (a *application) applyEditorMutation(user *authenticatedUser, m editorMutation) error {
	a.editorMu.Lock()
	defer a.editorMu.Unlock()

	mainPath := a.configPath
	mainDoc, err := loadYAMLDocument(mainPath)
	if err != nil {
		return err
	}

	docs := newEditorDocs()
	var slot pageSlot

	switch m.Op {
	case "addPage", "editStyling", "deleteThemePreset":
		// Not scoped to an existing page, so a user restricted to specific pages
		// can't do them and editing must be allowed globally.
		if len(a.userRestrictEditing(user)) > 0 || !a.Config.Server.AllowEditing {
			return &editorDisabledError{}
		}
	default:
		if slot, err = a.editablePageSlot(user, mainDoc, mainPath, docs, m.Page); err != nil {
			return err
		}
	}

	if m.Op == "addPage" {
		// Inline pages cannot live in a pages block written as include keys.
		if separatePageFilesEnabled() || isIncludeBlock(pagesContainer(mainDoc)) {
			return a.addPageFile(mainDoc, mainPath, m)
		}
		return a.addPageInline(mainDoc, mainPath, m)
	}

	if m.Op == "editStyling" {
		root := documentRoot(mainDoc)
		if m.PresetKey != "" {
			err = applyThemePreset(root, m.PresetKey, m.Theme)
		} else if err = applyStylingSection(root, "theme", m.Theme); err == nil {
			err = applyStylingSection(root, "branding", m.Branding)
		}
		if err != nil {
			return err
		}
		return a.writeDocument(mainPath, mainDoc)
	}

	if m.Op == "deleteThemePreset" {
		root := documentRoot(mainDoc)
		if m.PresetKey == "" {
			resetBaseTheme(root)
		} else {
			removeThemePreset(root, m.PresetKey)
		}
		return a.writeDocument(mainPath, mainDoc)
	}

	if m.Op == "editPage" {
		if len(a.userRestrictEditing(user)) > 0 {
			if err := restrictBackgroundFields(slot.node, m.Fields); err != nil {
				return err
			}
		}
		if err := applyPageFields(slot.node, m.Fields); err != nil {
			return err
		}
		setBlockStyleDeep(slot.node)
		return a.writeDocument(slot.path, slot.doc)
	}

	if m.Op == "removePage" {
		return a.removePageSlot(slot)
	}

	columns, err := pageColumns(slot, m.Page)
	if err != nil {
		return err
	}
	docs.trackPage(slot)
	docs.pagePath = filepath.Clean(slot.path)

	var dstColSlots []widgetSlot
	var dstNode *yaml.Node
	if m.Op == "moveWidgetToPage" {
		dst, err := a.editablePageSlot(user, mainDoc, mainPath, docs, m.ToPage)
		if err != nil {
			return err
		}
		dstColumns, err := pageColumns(dst, m.ToPage)
		if err != nil {
			return err
		}
		docs.trackPage(dst)
		dstNode = dst.node
		dstColSlots = expandWidgetSlots(dstColumns, filepath.Clean(dst.path), docs, 0)
		// Lands at the bottom of the first full column, the user arranges it from that page.
		m.ToPath = []int{max(0, slices.IndexFunc(dstColSlots, func(s widgetSlot) bool {
			return scalarValue(getMappingValue(s.node, "size")) == "full"
		})), math.MaxInt}
	}

	if err := mutateColumns(columns, dstColSlots, m, docs); err != nil {
		return err
	}

	setBlockStyleDeep(slot.node)
	setBlockStyleDeep(dstNode)

	return a.writeEditorDocs(docs)
}

func pageColumns(slot pageSlot, index int) (*yaml.Node, error) {
	columns := getMappingValue(slot.node, "columns")
	if columns == nil || (columns.Kind != yaml.SequenceNode && columns.Kind != yaml.MappingNode) {
		return nil, fmt.Errorf("page %d has no columns", index)
	}
	return columns, nil
}

func (a *application) editablePageSlot(user *authenticatedUser, mainDoc *yaml.Node, mainPath string, docs *editorDocs, index int) (pageSlot, error) {
	slots := expandPageSlots(mainDoc, mainPath, docs)
	if !validIndex(slots, index) {
		return pageSlot{}, fmt.Errorf("page %d out of range", index)
	}
	slot := slots[index]
	if slot.doc == nil {
		return pageSlot{}, fmt.Errorf("page %d could not be read from %s", index, slot.path)
	}

	// Matched by name, so an index can only ever authorise the page it actually points at.
	configPage := a.configPageForSlot(slot, index)
	if configPage == nil || !a.EditingAllowedForPage(user, configPage) {
		return pageSlot{}, &editorDisabledError{}
	}
	return slot, nil
}

func setBlockStyleDeep(n *yaml.Node) {
	if n == nil {
		return
	}
	if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
		n.Style = 0
	}
	for _, c := range n.Content {
		setBlockStyleDeep(c)
	}
}

// dstColSlots holds the columns of the page a widget moves to, nil means the same page.
func mutateColumns(columns *yaml.Node, dstColSlots []widgetSlot, m editorMutation, docs *editorDocs) error {
	colSlots := expandWidgetSlots(columns, docs.pagePath, docs, 0)
	if dstColSlots == nil {
		dstColSlots = colSlots
	}

	switch m.Op {
	case "addColumn":
		size := orDefault(m.Size, "full")
		if size != "small" && size != "full" {
			return fmt.Errorf("invalid column size %q", size)
		}
		col := newMappingNode()
		addPair(col, "size", scalarNode(size))
		addPair(col, "widgets", sequenceNode())

		seq, at := widgetInsertPoint(colSlots, columns, m.Index)
		if seq == nil {
			return errNoIncludeToWriteInto("column")
		}
		seq.Content = insertNode(seq.Content, at, col)
		return nil
	case "removeColumn":
		if !validIndex(colSlots, m.Column) {
			return fmt.Errorf("column %d out of range", m.Column)
		}
		slot := colSlots[m.Column]
		slot.seq.Content = removeNode(slot.seq.Content, slot.index)
		pruneEmptyInclude(slot)
		return nil
	case "setColumnSize":
		if !validIndex(colSlots, m.Column) {
			return fmt.Errorf("column %d out of range", m.Column)
		}
		if m.Size != "small" && m.Size != "full" {
			return fmt.Errorf("invalid column size %q", m.Size)
		}
		setMappingKey(colSlots[m.Column].node, "size", scalarNode(m.Size))
		return nil
	case "moveColumn":
		if !validIndex(colSlots, m.Column) || !validIndex(colSlots, m.Index) {
			return fmt.Errorf("column %d or %d out of range", m.Column, m.Index)
		}
		return swapColumns(colSlots, m.Column, m.Index, docs)
	}

	widgets, owner, err := resolveWidgets(colSlots, m.Path, docs)
	if err != nil {
		return err
	}

	index := m.Path[len(m.Path)-1]
	slots := expandWidgetSlots(widgets, owner, docs, 0)

	switch m.Op {
	case "addWidget":
		node, err := buildWidgetNode(m.WidgetType, m.Fields, m.RawFields)
		if err != nil {
			return err
		}
		seq, at := widgetInsertPoint(slots, widgets, index)
		if seq == nil {
			return errNoIncludeToWriteInto("widget")
		}
		if builder, _ := m.Fields["builder"].(string); separateWidgetFilesEnabled() && m.WidgetType == "custom-api" && builder != "" {
			title, _ := m.Fields["title"].(string)
			node = docs.splitWidgetFile(docs.ownerOf(seq), node, orDefault(title, "custom-api"))
		}
		seq.Content = insertNode(seq.Content, at, node)
	case "editWidget":
		if !validIndex(slots, index) {
			return fmt.Errorf("widget index out of range")
		}
		if err := editWidgetNode(slots[index].node, m.Fields, m.RawFields); err != nil {
			return err
		}
	case "duplicateWidget":
		if !validIndex(slots, index) {
			return fmt.Errorf("widget index out of range")
		}
		seq, at := widgetInsertPoint(slots, widgets, index+1)
		clone, err := cloneWidget(slots[index], filepath.Dir(docs.ownerOf(seq)), docs)
		if err != nil {
			return err
		}
		seq.Content = insertNode(seq.Content, at, clone)
	case "removeWidget":
		if !validIndex(slots, index) {
			return fmt.Errorf("widget index out of range")
		}
		slot := slots[index]
		slot.seq.Content = removeNode(slot.seq.Content, slot.index)
		pruneEmptyInclude(slot)
	case "moveWidget", "moveWidgetToPage":
		if isIntPrefix(m.Path, m.ToPath) {
			return fmt.Errorf("cannot move a container into itself")
		}
		if !validIndex(slots, index) {
			return fmt.Errorf("widget index out of range")
		}
		slot := slots[index]
		dstWidgets, dstOwner, err := resolveWidgets(dstColSlots, m.ToPath, docs)
		if err != nil {
			return err
		}
		dstSlots := expandWidgetSlots(dstWidgets, dstOwner, docs, 0)
		dstSeq, dstIndex := widgetInsertPoint(dstSlots, dstWidgets, m.ToPath[len(m.ToPath)-1])
		if dstSeq == nil {
			return errNoIncludeToWriteInto("widget")
		}

		rebaseIncludes(slot.node, filepath.Dir(slot.ownerPath), filepath.Dir(docs.ownerOf(dstSeq)))
		slot.seq.Content = removeNode(slot.seq.Content, slot.index)
		if dstSeq == slot.seq && dstIndex > slot.index {
			dstIndex--
		}
		dstSeq.Content = insertNode(dstSeq.Content, dstIndex, slot.node)
		// Inserting above the include entry pushed it down, pruning at the old index would drop its neighbour.
		if slot.seq != slot.outerSeq && dstSeq == slot.outerSeq && dstIndex <= slot.outerIdx {
			slot.outerIdx++
		}
		pruneEmptyInclude(slot)
	default:
		return fmt.Errorf("unknown op: %s", m.Op)
	}
	return nil
}

func swapColumns(slots []widgetSlot, from, to int, docs *editorDocs) error {
	a, b := slots[from], slots[to]
	if a.node == b.node {
		return nil
	}

	alone := func(s widgetSlot) bool { return s.seq == s.outerSeq || len(s.seq.Content) == 1 }
	aSeq, bSeq := a.seq, b.seq

	if a.outerSeq == b.outerSeq && a.outerIdx != b.outerIdx && alone(a) && alone(b) {
		// Swapping the include lines keeps every column in its own file.
		aSeq, bSeq = a.outerSeq, b.outerSeq
		for i := range ternary(isIncludeBlock(aSeq), 2, 1) {
			aSeq.Content[a.outerIdx+i], aSeq.Content[b.outerIdx+i] = aSeq.Content[b.outerIdx+i], aSeq.Content[a.outerIdx+i]
		}
	} else {
		for i, s := range slots {
			if i != from && i != to && (s.node == a.node || s.node == b.node) {
				return fmt.Errorf("cannot move this column, its file is included more than once on this page")
			}
		}
		aPath, bPath := docs.ownerOf(aSeq), docs.ownerOf(bSeq)
		aDir, bDir := filepath.Dir(aPath), filepath.Dir(bPath)
		if aDir != bDir {
			if err := errors.Join(expandCrossingAliases(docs.docs[aPath], a.node, false), expandCrossingAliases(docs.docs[bPath], b.node, false)); err != nil {
				return err
			}
		}
		// Read back from the lists, since a column that is itself an alias was just replaced by its copy.
		aNode, bNode := aSeq.Content[a.index], bSeq.Content[b.index]
		rebaseIncludes(aNode, aDir, bDir)
		rebaseIncludes(bNode, bDir, aDir)
		aSeq.Content[a.index], bSeq.Content[b.index] = bNode, aNode
	}

	for _, seq := range []*yaml.Node{aSeq, bSeq} {
		if doc := docs.docs[docs.ownerOf(seq)]; doc != nil {
			if err := expandBrokenAliases(doc, map[string]*yaml.Node{}); err != nil {
				return err
			}
		}
	}
	return nil
}

// Replaces aliases between the column and the rest of its file with copies, so rebasing the column's includes affects only the column.
func expandCrossingAliases(n, column *yaml.Node, inside bool) error {
	if n == nil {
		return nil
	}
	for i, c := range n.Content {
		childInside := inside || c == column
		if c.Kind == yaml.AliasNode && containsNode(column, c.Alias) != childInside {
			clone, err := cloneNode(c.Alias)
			if err != nil {
				return err
			}
			n.Content[i] = clone
			continue
		}
		if err := expandCrossingAliases(c, column, childInside); err != nil {
			return err
		}
	}
	return nil
}

// Replaces aliases with a copy of their target when the anchor no longer precedes them in the same file.
func expandBrokenAliases(n *yaml.Node, anchors map[string]*yaml.Node) error {
	if n.Anchor != "" {
		anchors[n.Anchor] = n
	}
	for i, c := range n.Content {
		if c.Kind == yaml.AliasNode && anchors[c.Value] != c.Alias {
			clone, err := cloneNode(c.Alias)
			if err != nil {
				return err
			}
			n.Content[i] = clone
			continue
		}
		if err := expandBrokenAliases(c, anchors); err != nil {
			return err
		}
	}
	return nil
}

func pruneEmptyInclude(slot widgetSlot) {
	if slot.seq == slot.outerSeq || len(slot.seq.Content) > 0 {
		return
	}
	if !validIndex(slot.outerSeq.Content, slot.outerIdx) {
		return
	}

	if isIncludeBlock(slot.outerSeq) {
		if isIncludeKeyNode(slot.outerSeq.Content[slot.outerIdx]) {
			slot.outerSeq.Content = removeNodePair(slot.outerSeq.Content, slot.outerIdx)
			emptyIncludeBlockToList(slot.outerSeq)
		}
		return
	}

	if includeTarget(slot.outerSeq.Content[slot.outerIdx]) != "" {
		slot.outerSeq.Content = removeNode(slot.outerSeq.Content, slot.outerIdx)
	}
}

// An include block that lost its last entry has to become an empty list, since that is what the merged config expects there.
func emptyIncludeBlockToList(n *yaml.Node) {
	if isIncludeBlock(n) && len(n.Content) == 0 {
		n.Kind = yaml.SequenceNode
		n.Tag = "!!seq"
		n.Style = 0
	}
}

func errNoIncludeToWriteInto(kind string) error {
	return fmt.Errorf("cannot add a %s to an empty include block, add it to one of the included files first", kind)
}

func resolveWidgets(colSlots []widgetSlot, path []int, docs *editorDocs) (*yaml.Node, string, error) {
	if len(path) < 2 {
		return nil, "", fmt.Errorf("invalid widget path")
	}

	if !validIndex(colSlots, path[0]) {
		return nil, "", fmt.Errorf("column %d out of range", path[0])
	}

	column := colSlots[path[0]]
	widgets := getMappingValue(column.node, "widgets")
	if widgets == nil {
		widgets = sequenceNode()
		addPair(column.node, "widgets", widgets)
	}

	owner := column.ownerPath
	for _, wi := range path[1 : len(path)-1] {
		slots := expandWidgetSlots(widgets, owner, docs, 0)
		if !validIndex(slots, wi) {
			return nil, "", fmt.Errorf("widget %d out of range", wi)
		}
		container := slots[wi]
		inner := getMappingValue(container.node, "widgets")
		if inner == nil {
			inner = sequenceNode()
			addPair(container.node, "widgets", inner)
		}
		widgets, owner = inner, container.ownerPath
	}

	return widgets, owner, nil
}

func isIntPrefix(prefix, full []int) bool {
	if len(prefix) > len(full) {
		return false
	}
	for i := range prefix {
		if prefix[i] != full[i] {
			return false
		}
	}
	return true
}

func applyPageFields(pageNode *yaml.Node, fields map[string]any) error {
	for _, k := range sortedKeys(fields) {
		v := fields[k]
		if k == "name" && isEmptyValue(v) {
			continue
		}
		// Drop values equal to their default, global-background defaults to true.
		if isEmptyValue(v) || v == (k == "global-background") {
			removeMappingKey(pageNode, k)
			continue
		}
		node := valueNode(v)
		if err := sanitizeEditorValue(k, getMappingValue(pageNode, k), node); err != nil {
			return err
		}
		setPageMappingKey(pageNode, k, node)
	}

	return nil
}

// parseYAMLIncludes is a textual preprocessor that matches any line, so an include smuggled in
// as a key or inside a multi-line value would make the loader read, and removePage delete, an
// arbitrary file.
func rejectIncludeDirective(key string, node *yaml.Node) error {
	if key == "$include" || key == "!include" || configIncludePattern.MatchString(nodeToText(node)) {
		return &editorValidationError{err: fmt.Errorf("field %s must not contain an include directive", key), field: key}
	}

	return nil
}

// Keys are written raw and expand on load like values, so client-supplied ones can't hold ${...} refs.
func rejectVariableKey(key string) error {
	if strings.Contains(key, "${") {
		return fmt.Errorf("key %q must not contain ${", key)
	}
	return nil
}

// Only typed refs like ${secret:x} and ${readFileFromEnv:x}, plain ${VAR} refs to .env variables stay allowed.
var editorConfigVariablePattern = regexp.MustCompile(`\\?\$\{(?:` + configVarTypeSecret + `|` + configVarTypeFileFromEnv + `):[a-zA-Z0-9_-]+\}`)

// Rejects includes and escapes typed ${...} refs in new or changed scalars, since they expand on reload and would leak secrets and files.
func sanitizeEditorValue(key string, old, value *yaml.Node) error {
	if err := rejectVariableKey(key); err != nil {
		return err
	}
	if err := rejectIncludeDirective(key, value); err != nil {
		return err
	}

	kept := map[string]bool{}
	for _, n := range nodeTree(old, nil) {
		kept[n.Value] = true
	}

	for _, n := range nodeTree(value, nil) {
		if n.Kind == yaml.MappingNode {
			for i := 0; i < len(n.Content); i += 2 {
				if k := n.Content[i].Value; !kept[k] {
					if err := rejectVariableKey(k); err != nil {
						return err
					}
				}
			}
		}
		refs := editorConfigVariablePattern.FindAllString(n.Value, -1)
		if len(refs) == 0 {
			continue
		}
		if !kept[n.Value] {
			n.Value = editorConfigVariablePattern.ReplaceAllStringFunc(n.Value, func(ref string) string {
				return ternary(ref[0] == '\\', ref, `\`+ref)
			})
			refs = editorConfigVariablePattern.FindAllString(n.Value, -1)
		}
		// Double quotes would write the backslash as \\, which the expander turns into the invalid escape \$, and the emitter picks them itself for tabs and line breaks unless the scalar is literal.
		breaks := strings.ContainsAny(n.Value, "\t\n")
		if (breaks || n.Style&yaml.DoubleQuotedStyle != 0) && slices.ContainsFunc(refs, func(ref string) bool { return ref[0] == '\\' }) {
			n.Style = n.Style&^(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle|yaml.FoldedStyle) | ternary(breaks, yaml.LiteralStyle, yaml.SingleQuotedStyle)
		}
	}

	return nil
}

func nodeTree(n *yaml.Node, out []*yaml.Node) []*yaml.Node {
	if n == nil {
		return out
	}
	out = append(out, n)
	for _, c := range n.Content {
		out = nodeTree(c, out)
	}
	return out
}

func setPageMappingKey(m *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = value
			return
		}
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "columns" {
			out := make([]*yaml.Node, 0, len(m.Content)+2)
			out = append(out, m.Content[:i]...)
			out = append(out, scalarNode(key), value)
			out = append(out, m.Content[i:]...)
			m.Content = out
			return
		}
	}
	addPair(m, key, value)
}

func newPageMapping(m editorMutation) (*yaml.Node, error) {
	page := newMappingNode()
	addPair(page, "name", scalarNode(orDefault(m.Title, "New Page")))

	columns := sequenceNode()
	layout := m.Layout
	if len(layout) == 0 {
		layout = []string{"full"}
	}
	for _, size := range layout {
		col := newMappingNode()
		addPair(col, "size", scalarNode(size))
		addPair(col, "widgets", sequenceNode())
		columns.Content = append(columns.Content, col)
	}
	addPair(page, "columns", columns)
	return page, sanitizeEditorValue("name", nil, page)
}

func separatePageFilesEnabled() bool {
	switch os.Getenv("EDITOR_SEPARATE_PAGE_FILES") {
	case "false", "0", "f":
		return false
	}
	return true
}

func separateWidgetFilesEnabled() bool {
	switch os.Getenv("EDITOR_SEPARATE_WIDGET_FILES") {
	case "true", "1", "t":
		return true
	}
	return false
}

// Moves a new widget into its own file next to the owning file and returns the include entry pointing at it.
func (d *editorDocs) splitWidgetFile(ownerPath string, node *yaml.Node, title string) *yaml.Node {
	dir := filepath.Dir(ownerPath)
	file := uniquePageFileName(dir, title)
	d.track(filepath.Join(dir, file), &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{
		{Kind: yaml.SequenceNode, Content: []*yaml.Node{node}},
	}})

	include := newMappingNode()
	addPair(include, "$include", scalarNode(file))
	return include
}

// Keeps a new include entry in the sigil the config already uses.
func pagesIncludeSigil(pages *yaml.Node) string {
	sigil := "$include"
	for i := 0; i+1 < len(pages.Content); i += 2 {
		if isIncludeKey(pages.Content[i].Value) {
			sigil = pages.Content[i].Value
		}
	}
	return sigil
}

func (a *application) addPageInline(mainDoc *yaml.Node, mainPath string, m editorMutation) error {
	pages := pagesContainer(mainDoc)
	if pages == nil {
		pages = sequenceNode()
		addPair(documentRoot(mainDoc), "pages", pages)
	}
	if pages.Kind != yaml.SequenceNode {
		return fmt.Errorf("pages must be a list to hold a page written into the main config")
	}

	page, err := newPageMapping(m)
	if err != nil {
		return err
	}
	setBlockStyleDeep(page)
	pages.Content = append(pages.Content, page)

	return a.writeDocument(mainPath, mainDoc)
}

func (a *application) addPageFile(mainDoc *yaml.Node, mainPath string, m editorMutation) error {
	pages := pagesContainer(mainDoc)
	if pages == nil {
		pages = sequenceNode()
		addPair(documentRoot(mainDoc), "pages", pages)
	}
	if pages.Kind != yaml.SequenceNode && !isIncludeBlock(pages) {
		return fmt.Errorf("pages must be a list of pages or include directives")
	}

	dir := filepath.Dir(mainPath)
	file := uniquePageFileName(dir, orDefault(m.Title, "New Page"))
	pagePath := filepath.Join(dir, file)

	page, err := newPageMapping(m)
	if err != nil {
		return err
	}
	setBlockStyleDeep(page)
	pageDoc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{
		{Kind: yaml.SequenceNode, Column: includedPagesIndent(mainPath, pages) + 1, Content: []*yaml.Node{page}},
	}}
	pageContents, err := marshalDocument(pageDoc)
	if err != nil {
		return err
	}
	if err := os.WriteFile(pagePath, pageContents, 0o644); err != nil {
		if isWriteBlockedError(err) {
			return &editorPermissionError{pagePath, err}
		}
		return err
	}

	if isIncludeBlock(pages) {
		addPair(pages, pagesIncludeSigil(pages), scalarNode(file))
	} else {
		include := newMappingNode()
		addPair(include, "$include", scalarNode(file))
		pages.Content = append(pages.Content, include)
	}

	if err := a.writeDocument(mainPath, mainDoc); err != nil {
		os.Remove(pagePath)
		return err
	}
	return nil
}

// How far the included page files are indented on their own, which a new page file has to match to line up with them.
func includedPagesIndent(mainPath string, pages *yaml.Node) int {
	main, err := os.ReadFile(mainPath)
	if err != nil {
		return 0
	}
	merged, _, err := parseYAMLIncludes(mainPath)
	if err != nil {
		return 0
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(merged, &doc); err != nil {
		return 0
	}
	mergedPages := pagesContainer(&doc)
	if mergedPages == nil || pages.Column == 0 {
		return 0
	}
	return max(0, contentIndent(mergedPages, merged)-contentIndent(pages, main))
}

// Drops one page, then deletes any include file it leaves empty along with the entry pointing at it.
func (a *application) removePageSlot(slot pageSlot) error {
	c := slot.container
	if c == nil {
		return fmt.Errorf("page in %s cannot be removed", slot.path)
	}

	if slot.index >= 0 {
		if !validIndex(c.node.Content, slot.index) {
			return fmt.Errorf("page is no longer at index %d of %s", slot.index, c.path)
		}
		c.node.Content = removeNode(c.node.Content, slot.index)
	}

	// A page addressed with index -1 was the whole include file, so that file is empty now.
	survivor, doomed := prunePageContainers(c, slot.index < 0)
	if err := a.writeDocument(survivor.path, survivor.doc); err != nil {
		return err
	}

	// Only once the config on disk is valid without them, so a rollback leaves the include intact.
	for _, path := range doomed {
		os.Remove(path)
	}
	return nil
}

// Walks up from the container the page was removed from, dooming every include file left with no pages and returning the one container still worth writing.
func prunePageContainers(c *pageContainer, emptied bool) (*pageContainer, []string) {
	var doomed []string

	for {
		holdsPages := !emptied && (c.node.Kind != yaml.SequenceNode || len(c.node.Content) > 0)
		if holdsPages || c.parent == nil {
			return c, doomed
		}

		doomed = append(doomed, c.path)
		if isIncludeBlock(c.parent.node) {
			c.parent.node.Content = removeNodePair(c.parent.node.Content, c.parentIdx)
			emptyIncludeBlockToList(c.parent.node)
		} else {
			c.parent.node.Content = removeNode(c.parent.node.Content, c.parentIdx)
		}
		c, emptied = c.parent, false
	}
}

func uniquePageFileName(dir, title string) string {
	base := titleToSlug(title)
	base = pageFileNamePattern.ReplaceAllString(base, "")
	base = strings.Trim(base, "-")
	// The slug pattern already strips dots and slashes, the check keeps that guarantee explicit at the path sink.
	if base == "" || strings.Contains(base, "..") || strings.ContainsAny(base, `/\`) {
		base = "page"
	}

	name := base + ".yml"
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(dir, name)); os.IsNotExist(err) {
			return name
		}
		name = fmt.Sprintf("%s-%d.yml", base, i)
	}
}

func (a *application) writeDocument(path string, doc *yaml.Node) error {
	candidate, err := marshalDocument(doc)
	if err != nil {
		return err
	}
	return a.writeConfigCandidates(map[string][]byte{path: candidate})
}

func (a *application) writeConfigCandidates(candidates map[string][]byte) error {
	if len(candidates) == 0 {
		return nil
	}

	originals := map[string][]byte{}
	created := map[string]bool{}
	perms := map[string]os.FileMode{}

	for path, candidate := range candidates {
		if err := checkIncludesStayInConfigDir(candidate, filepath.Dir(path), filepath.Dir(a.configPath)); err != nil {
			return &editorValidationError{err: err, field: "$include"}
		}

		perms[path] = os.FileMode(0o644)
		if info, err := os.Stat(path); err == nil {
			perms[path] = info.Mode()
		}

		// A file the editor is creating rolls back by removal, any other unreadable original is refused rather than risk truncating.
		original, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			created[path] = true
		} else if err != nil {
			return err
		}
		originals[path] = original
	}

	var written []string
	rollback := func() {
		for _, path := range written {
			if created[path] {
				os.Remove(path)
				continue
			}
			os.WriteFile(path, originals[path], perms[path])
		}
	}

	for path, candidate := range candidates {
		if err := os.WriteFile(path, candidate, perms[path]); err != nil {
			if created[path] {
				os.Remove(path)
			}
			rollback()
			if isWriteBlockedError(err) {
				return &editorPermissionError{path, err}
			}
			return err
		}
		written = append(written, path)
	}

	merged, _, err := parseYAMLIncludes(a.configPath)
	if err == nil {
		_, err = newConfigFromYAML(merged)
	}
	if err != nil {
		rollback()
		return &editorValidationError{err: err}
	}

	return nil
}

func (a *application) writeEditorDocs(docs *editorDocs) error {
	candidates := map[string][]byte{}

	for path := range docs.write {
		doc, ok := docs.docs[path]
		if !ok {
			continue
		}
		root := documentRoot(doc)
		if root.Kind == 0 {
			continue
		}
		if _, isPage := docs.pageFiles[path]; !isPage {
			setBlockStyleDeep(root)
		}

		candidate, err := marshalDocument(doc)
		if err != nil {
			return err
		}
		if root.Kind == yaml.SequenceNode && len(root.Content) == 0 {
			candidate = nil
		}
		if bytes.Equal(candidate, docs.original[path]) {
			continue
		}
		candidates[path] = candidate
	}

	return a.writeConfigCandidates(candidates)
}

// Second line of defence behind rejectIncludeDirective, covering anything the editor writes.
// Targets resolve against the file holding them, the same way parseYAMLIncludes reads them.
func checkIncludesStayInConfigDir(candidate []byte, fileDir, dir string) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}

	for _, match := range configIncludePattern.FindAllSubmatch(candidate, -1) {
		target := strings.TrimSpace(string(match[2]))

		path := target
		if !filepath.IsAbs(path) {
			path = filepath.Join(fileDir, path)
		}

		abs, err := filepath.Abs(path)
		if err != nil || !strings.HasPrefix(abs, absDir+string(filepath.Separator)) {
			return fmt.Errorf("include %q is outside the config directory", target)
		}
	}

	return nil
}

type editorDocs struct {
	docs     map[string]*yaml.Node
	original map[string][]byte
	// Documents writeEditorDocs may save, so files opened only to enumerate pages are never rewritten.
	write    map[string]struct{}
	pagePath string
	// Files holding an edited page, only that page's node is restyled there instead of the whole file.
	pageFiles map[string]struct{}
}

func newEditorDocs() *editorDocs {
	return &editorDocs{
		docs:      map[string]*yaml.Node{},
		original:  map[string][]byte{},
		write:     map[string]struct{}{},
		pageFiles: map[string]struct{}{},
	}
}

func (d *editorDocs) trackPage(slot pageSlot) {
	d.track(slot.path, slot.doc)
	d.pageFiles[filepath.Clean(slot.path)] = struct{}{}
}

func (d *editorDocs) track(path string, doc *yaml.Node) {
	path = filepath.Clean(path)
	d.write[path] = struct{}{}
	if _, ok := d.docs[path]; ok {
		return
	}
	d.docs[path] = doc
	if b, err := os.ReadFile(path); err == nil {
		d.original[path] = b
	}
}

// Finds the loaded file whose tree holds the node, since an insertion point can sit in any included file.
func (d *editorDocs) ownerOf(n *yaml.Node) string {
	for path, doc := range d.docs {
		if containsNode(doc, n) {
			return path
		}
	}
	return d.pagePath
}

func containsNode(root, n *yaml.Node) bool {
	if root == n {
		return true
	}
	for _, c := range root.Content {
		if containsNode(c, n) {
			return true
		}
	}
	return false
}

func (d *editorDocs) load(ownerPath, file string) (string, *yaml.Node, error) {
	path, doc, err := d.loadRead(ownerPath, file)
	if err != nil {
		return "", nil, err
	}
	d.write[path] = struct{}{}
	// Widget and column files are saved at column 0, where entries added next to them line up.
	documentRoot(doc).Column = 1
	return path, doc, nil
}

// Parses a document into the shared cache without making it a write candidate.
func (d *editorDocs) loadRead(ownerPath, file string) (string, *yaml.Node, error) {
	path := file
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(ownerPath), file)
	}
	path = filepath.Clean(path)

	if doc, ok := d.docs[path]; ok {
		return path, doc, nil
	}

	b, err := os.ReadFile(path)
	if err != nil {
		return "", nil, err
	}
	doc, err := parseYAMLDocument(b)
	if err != nil {
		return "", nil, err
	}

	d.docs[path] = doc
	d.original[path] = b
	return path, doc, nil
}

type widgetSlot struct {
	node      *yaml.Node
	ownerPath string
	seq       *yaml.Node
	index     int
	outerSeq  *yaml.Node
	outerIdx  int
}

// Flattens a list of widgets or columns into addressable slots, following includes in either list shape.
func expandWidgetSlots(list *yaml.Node, ownerPath string, docs *editorDocs, depth int) []widgetSlot {
	var slots []widgetSlot
	if list == nil {
		return slots
	}

	if isIncludeBlock(list) {
		for _, entry := range includeBlockEntries(list) {
			// The block holds no entries of its own, so an unreadable include contributes nothing.
			expanded, _ := includedWidgetSlots(entry.file, ownerPath, docs, depth, list, entry.index)
			slots = append(slots, expanded...)
		}
		return slots
	}

	if list.Kind != yaml.SequenceNode {
		return slots
	}

	for i, item := range list.Content {
		raw := widgetSlot{node: item, ownerPath: ownerPath, seq: list, index: i, outerSeq: list, outerIdx: i}

		include := includeTarget(item)
		if include == "" {
			slots = append(slots, raw)
			continue
		}

		expanded, ok := includedWidgetSlots(include, ownerPath, docs, depth, list, i)
		if !ok {
			slots = append(slots, raw)
			continue
		}
		slots = append(slots, expanded...)
	}

	return slots
}

func includedWidgetSlots(include, ownerPath string, docs *editorDocs, depth int, outerSeq *yaml.Node, outerIdx int) ([]widgetSlot, bool) {
	if depth >= CONFIG_INCLUDE_RECURSION_DEPTH_LIMIT {
		return nil, false
	}

	includePath, includeDoc, err := docs.load(ownerPath, include)
	if err != nil {
		return nil, false
	}

	includeRoot := documentRoot(includeDoc)
	// An empty file stands for nothing at all, which is what the textual preprocessor produces.
	if includeRoot.Kind == 0 || includeRoot.Tag == "!!null" {
		return nil, true
	}
	if includeRoot.Kind != yaml.SequenceNode {
		return nil, false
	}

	var slots []widgetSlot
	for _, s := range expandWidgetSlots(includeRoot, includePath, docs, depth+1) {
		if s.seq == includeRoot && s.index == 0 {
			s.outerSeq, s.outerIdx = outerSeq, outerIdx
		}
		slots = append(slots, s)
	}
	return slots, true
}

// An include block holds no entries of its own, so a new entry has to land inside one of the files it points at.
func widgetInsertPoint(slots []widgetSlot, list *yaml.Node, index int) (*yaml.Node, int) {
	if index < 0 {
		index = 0
	}
	block := isIncludeBlock(list)

	if index >= len(slots) {
		if !block {
			return list, len(list.Content)
		}
		if len(slots) == 0 {
			return nil, 0
		}
		last := slots[len(slots)-1]
		return last.seq, len(last.seq.Content)
	}

	s := slots[index]
	if s.index == 0 && !block {
		return s.outerSeq, s.outerIdx
	}
	return s.seq, s.index
}

// A node holding pages, linked to its parent so an emptied include file and its entry can be pruned all the way up.
type pageContainer struct {
	path      string
	doc       *yaml.Node
	node      *yaml.Node
	parent    *pageContainer
	parentIdx int
}

type pageSlot struct {
	node      *yaml.Node
	doc       *yaml.Node
	path      string
	container *pageContainer
	// index inside container.node.Content, or -1 when the include file is one bare page mapping.
	index int
}

func pagesContainer(mainDoc *yaml.Node) *yaml.Node {
	return getMappingValue(documentRoot(mainDoc), "pages")
}

// Flattens the pages node into one slot per page of the merged config, so editor page indices keep matching it.
func expandPageSlots(mainDoc *yaml.Node, mainPath string, docs *editorDocs) []pageSlot {
	pages := pagesContainer(mainDoc)
	if pages == nil {
		return nil
	}

	root := &pageContainer{path: filepath.Clean(mainPath), doc: mainDoc, node: pages}

	return expandContainerPages(root, docs, 0)
}

func expandContainerPages(c *pageContainer, docs *editorDocs, depth int) []pageSlot {
	var slots []pageSlot

	if isIncludeBlock(c.node) {
		// A dash-less pages block is a mapping of include keys that the textual preprocessor turns into a page list.
		for _, entry := range includeBlockEntries(c.node) {
			slots = append(slots, includedPageSlots(entry.file, c, entry.index, docs, depth)...)
		}
		return slots
	}

	if c.node.Kind != yaml.SequenceNode {
		return slots
	}

	for i, item := range c.node.Content {
		if include := includeTarget(item); include != "" {
			slots = append(slots, includedPageSlots(include, c, i, docs, depth)...)
			continue
		}
		slots = append(slots, pageSlot{node: item, doc: c.doc, path: c.path, container: c, index: i})
	}

	return slots
}

func includedPageSlots(include string, parent *pageContainer, parentIdx int, docs *editorDocs, depth int) []pageSlot {
	if depth >= CONFIG_INCLUDE_RECURSION_DEPTH_LIMIT {
		return nil
	}

	path, doc, err := docs.loadRead(parent.path, include)
	if err != nil {
		// The running config still holds this page, so it keeps its position instead of shifting every later index.
		slog.Warn("Editor could not read an included page file", "file", include, "error", err)
		return []pageSlot{{node: newMappingNode(), path: include}}
	}

	child := &pageContainer{path: path, doc: doc, node: documentRoot(doc), parent: parent, parentIdx: parentIdx}
	if child.node.Kind == yaml.MappingNode {
		return []pageSlot{{node: child.node, doc: doc, path: path, container: child, index: -1}}
	}

	return expandContainerPages(child, docs, depth+1)
}

// Pairs a slot with the parsed page it produced, confirmed by name so a stale index cannot resolve to a different page.
func (a *application) configPageForSlot(slot pageSlot, index int) *page {
	name := scalarValue(getMappingValue(slot.node, "name"))
	slug := scalarValue(getMappingValue(slot.node, "slug"))

	if index < len(a.Config.Pages) && pageMatchesNode(&a.Config.Pages[index], name, slug) {
		return &a.Config.Pages[index]
	}

	var found *page
	for i := range a.Config.Pages {
		if !pageMatchesNode(&a.Config.Pages[i], name, slug) {
			continue
		}
		if found != nil {
			return nil
		}
		found = &a.Config.Pages[i]
	}

	return found
}

func pageMatchesNode(p *page, name, slug string) bool {
	if p.Title != name {
		return false
	}
	// Duplicate slugs get a numeric suffix when the config loads, so a prefix match still counts.
	return slug == "" || p.Slug == slug || strings.HasPrefix(p.Slug, slug+"-")
}

func loadYAMLDocument(path string) (*yaml.Node, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseYAMLDocument(b)
}

func parseYAMLDocument(b []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	root := documentRoot(&doc)
	root.Column = contentIndent(root, b) + 1
	return &doc, nil
}

// With an anchor or tag in front, Column is the position of that instead of the content, so the first entry is looked up in the source.
func contentIndent(n *yaml.Node, source []byte) int {
	if n.Anchor == "" && n.Style&yaml.TaggedStyle == 0 {
		return max(0, n.Column-1)
	}
	if n.Style&yaml.FlowStyle != 0 || len(n.Content) == 0 {
		return 0
	}
	if n.Kind == yaml.MappingNode {
		return max(0, n.Content[0].Column-1)
	}

	// Only anchors, tags, comments and blank lines can come before the first dash.
	lines := bytes.Split(source, []byte("\n"))
	for _, line := range lines[min(max(0, n.Line-1), len(lines)):] {
		if entry := bytes.TrimLeft(line, " "); bytes.HasPrefix(entry, []byte("-")) {
			return len(line) - len(entry)
		}
	}
	return 0
}

func documentRoot(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0]
	}
	return doc
}

func isIncludeKey(key string) bool {
	return key == "$include" || key == "!include"
}

// "!include: file.yml" carries the directive as a YAML tag, which the parser keeps as "!include:".
func isIncludeTag(tag string) bool {
	return isIncludeKey(strings.TrimSuffix(tag, ":"))
}

func isIncludeKeyNode(key *yaml.Node) bool {
	return isIncludeKey(key.Value) || isIncludeTag(key.Tag)
}

// A list written as dash-less include keys parses as a mapping, so every list the editor walks can arrive in either shape.
func isIncludeBlock(list *yaml.Node) bool {
	return list != nil && list.Kind == yaml.MappingNode
}

// The paired index is the key's own position in the mapping, which is what removing an entry needs.
func includeBlockEntries(block *yaml.Node) []includeBlockEntry {
	var entries []includeBlockEntry
	for i := 0; i+1 < len(block.Content); i += 2 {
		key, value := block.Content[i], block.Content[i+1]
		if !isIncludeKeyNode(key) || value.Kind != yaml.ScalarNode {
			continue
		}
		entries = append(entries, includeBlockEntry{index: i, file: strings.TrimSpace(value.Value)})
	}
	return entries
}

type includeBlockEntry struct {
	index int
	file  string
}

func includeTarget(item *yaml.Node) string {
	if item.Kind == yaml.ScalarNode {
		if isIncludeTag(item.Tag) {
			return strings.TrimSpace(item.Value)
		}
		return ""
	}
	if item.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(item.Content); i += 2 {
		if isIncludeKeyNode(item.Content[i]) {
			return strings.TrimSpace(item.Content[i+1].Value)
		}
	}
	return ""
}

func getMappingValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setMappingKey(m *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = value
			return
		}
	}
	addPair(m, key, value)
}

func removeMappingKey(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

func buildWidgetNode(widgetType string, fields map[string]any, rawFields map[string]string) (*yaml.Node, error) {
	if widgetType == "" {
		return nil, fmt.Errorf("widget type is required")
	}
	typeNode := scalarNode(widgetType)
	if err := sanitizeEditorValue("type", nil, typeNode); err != nil {
		return nil, err
	}
	node := newMappingNode()
	addPair(node, "type", typeNode)
	return node, applyFieldsToNode(node, fields, rawFields)
}

func editWidgetNode(node *yaml.Node, fields map[string]any, rawFields map[string]string) error {
	return applyFieldsToNode(node, fields, rawFields)
}

func applyFieldsToNode(node *yaml.Node, fields map[string]any, rawFields map[string]string) error {
	for _, k := range sortedKeys(fields) {
		if isEmptyValue(fields[k]) {
			removeMappingKey(node, k)
			continue
		}
		value := valueNode(fields[k])
		if err := sanitizeEditorValue(k, getMappingValue(node, k), value); err != nil {
			return err
		}
		setMappingKey(node, k, value)
	}

	for _, k := range sortedStringKeys(rawFields) {
		if strings.TrimSpace(rawFields[k]) == "" {
			removeMappingKey(node, k)
			continue
		}
		parsed, err := parseYAMLValue(rawFields[k])
		if err != nil {
			return fmt.Errorf("field %s: %w", k, err)
		}
		if err := sanitizeEditorValue(k, getMappingValue(node, k), parsed); err != nil {
			return err
		}
		setMappingKey(node, k, parsed)
	}

	return nil
}

func applyStylingSection(root *yaml.Node, key string, fields map[string]any) error {
	if fields == nil {
		return nil
	}
	section := getMappingValue(root, key)
	if section == nil {
		section = newMappingNode()
		setMappingKey(root, key, section)
	}
	for _, k := range sortedKeys(fields) {
		v := fields[k]
		if isEmptyValue(v) || v == false || v == float64(0) {
			removeMappingKey(section, k)
			continue
		}
		value := valueNode(v)
		if err := sanitizeEditorValue(k, getMappingValue(section, k), value); err != nil {
			return err
		}
		setMappingKey(section, k, value)
	}
	if len(section.Content) == 0 {
		removeMappingKey(root, key)
	}
	return nil
}

func applyThemePreset(root *yaml.Node, key string, fields map[string]any) error {
	theme := getMappingValue(root, "theme")
	if theme == nil {
		theme = newMappingNode()
		setMappingKey(root, "theme", theme)
	}
	presets := getMappingValue(theme, "presets")
	if presets == nil {
		presets = newMappingNode()
		setMappingKey(theme, "presets", presets)
	}
	preset := getMappingValue(presets, key)
	if preset == nil {
		if err := rejectVariableKey(key); err != nil {
			return err
		}
		preset = newMappingNode()
		setMappingKey(presets, key, preset)
	}
	for _, k := range sortedKeys(fields) {
		v := fields[k]
		if isEmptyValue(v) || v == false || v == float64(0) {
			removeMappingKey(preset, k)
			continue
		}
		value := valueNode(v)
		if err := sanitizeEditorValue(k, getMappingValue(preset, k), value); err != nil {
			return err
		}
		setMappingKey(preset, k, value)
	}
	return nil
}

func removeThemePreset(root *yaml.Node, key string) {
	theme := getMappingValue(root, "theme")
	if theme == nil {
		return
	}
	presets := getMappingValue(theme, "presets")
	if presets == nil {
		return
	}
	removeMappingKey(presets, key)
	if len(presets.Content) == 0 {
		removeMappingKey(theme, "presets")
	}
}

func resetBaseTheme(root *yaml.Node) {
	theme := getMappingValue(root, "theme")
	if theme == nil {
		return
	}
	kept := theme.Content[:0:0]
	for i := 0; i+1 < len(theme.Content); i += 2 {
		if theme.Content[i+1].Kind == yaml.ScalarNode {
			continue
		}
		kept = append(kept, theme.Content[i], theme.Content[i+1])
	}
	theme.Content = kept
	if len(theme.Content) == 0 {
		removeMappingKey(root, "theme")
	}
}

func parseYAMLValue(text string) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return scalarNode(""), nil
	}
	return doc.Content[0], nil
}

func marshalDocument(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		enc.Close()
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}

	// Includes are merged as text, so a page file indented as a whole has to stay that way to line up with its siblings.
	if root := documentRoot(doc); doc.Kind == yaml.DocumentNode && root.Column > 1 {
		return indentLines(buf.Bytes(), root.Column-1), nil
	}
	return buf.Bytes(), nil
}

func indentLines(b []byte, width int) []byte {
	prefix := bytes.Repeat([]byte(" "), width)
	lines := bytes.SplitAfter(b, []byte("\n"))
	for i, line := range lines {
		if len(bytes.TrimRight(line, "\n")) > 0 {
			lines[i] = append(slices.Clone(prefix), line...)
		}
	}
	return bytes.Join(lines, nil)
}

func nodeToText(n *yaml.Node) string {
	if n.Kind == yaml.ScalarNode {
		return n.Value
	}
	b, _ := marshalDocument(n)
	return strings.TrimRight(string(b), "\n")
}

func scalarValue(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	return n.Value
}

func newMappingNode() *yaml.Node { return &yaml.Node{Kind: yaml.MappingNode} }

func sequenceNode() *yaml.Node { return &yaml.Node{Kind: yaml.SequenceNode} }

func scalarNode(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: v} }

func addPair(m *yaml.Node, key string, value *yaml.Node) {
	m.Content = append(m.Content, scalarNode(key), value)
}

func valueNode(v any) *yaml.Node {
	switch x := v.(type) {
	case bool:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(x)}
	case float64:
		if x == math.Trunc(x) {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatInt(int64(x), 10)}
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: strconv.FormatFloat(x, 'f', -1, 64)}
	case string:
		return scalarNode(x)
	case []any:
		seq := sequenceNode()
		for _, item := range x {
			seq.Content = append(seq.Content, valueNode(item))
		}
		return seq
	case map[string]any:
		// Escape hatch for list entries whose sub-field is edited as raw YAML.
		if raw, ok := x["$yaml"].(string); ok && len(x) == 1 {
			if parsed, err := parseYAMLValue(raw); err == nil {
				return parsed
			}
		}
		m := newMappingNode()
		for _, k := range orderedFieldKeys(x) {
			addPair(m, k, valueNode(x[k]))
		}
		return m
	default:
		return scalarNode(fmt.Sprintf("%v", v))
	}
}

func orderedFieldKeys(m map[string]any) []string {
	keys := sortedKeys(m)
	slices.SortStableFunc(keys, func(a, b string) int { return fieldOrderRank(a) - fieldOrderRank(b) })
	return keys
}

// Keeps restricted editors from changing the background of any other page.
func restrictBackgroundFields(pageNode *yaml.Node, fields map[string]any) error {
	delete(fields, "global-background")
	raw, ok := fields["page-background"]
	bg, _ := raw.(string)
	current := scalarValue(getMappingValue(pageNode, "page-background"))
	if !ok || strings.TrimSpace(bg) == current {
		return nil
	}
	if current != "" && pageNodeGlobalBackground(pageNode) {
		return &editorValidationError{err: errors.New("this background is shared with all pages and can't be changed here"), field: "page-background"}
	}
	if !isEmptyValue(bg) {
		fields["global-background"] = false
	}
	return nil
}

func pageNodeGlobalBackground(pageNode *yaml.Node) bool {
	var enabled bool
	n := getMappingValue(pageNode, "global-background")
	return n == nil || n.Decode(&enabled) != nil || enabled
}

func isEmptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	default:
		return false
	}
}

func insertNode(nodes []*yaml.Node, index int, node *yaml.Node) []*yaml.Node {
	if index < 0 || index > len(nodes) {
		return append(nodes, node)
	}
	nodes = append(nodes, nil)
	copy(nodes[index+1:], nodes[index:])
	nodes[index] = node
	return nodes
}

// Nested widgets are copied out of their includes and lose their api-id, so the copy shares no file or id with the original.
func cloneWidget(slot widgetSlot, dstDir string, docs *editorDocs) (*yaml.Node, error) {
	c, err := cloneNode(slot.node)
	if err != nil {
		return nil, err
	}
	removeMappingKey(c, "api-id")
	rebaseIncludes(c, filepath.Dir(slot.ownerPath), dstDir)

	if widgets := getMappingValue(slot.node, "widgets"); widgets != nil {
		if widgets.Kind == yaml.AliasNode {
			widgets = widgets.Alias
		}
		inner := sequenceNode()
		for _, child := range expandWidgetSlots(widgets, slot.ownerPath, docs, 0) {
			clone, err := cloneWidget(child, dstDir, docs)
			if err != nil {
				return nil, err
			}
			inner.Content = append(inner.Content, clone)
		}
		setMappingKey(c, "widgets", inner)
	}
	return c, nil
}

// Aliases are expanded and anchors dropped, so the copy never depends on or redefines an anchor of the original.
func cloneNode(n *yaml.Node, parents ...*yaml.Node) (*yaml.Node, error) {
	if slices.Contains(parents, n) {
		return nil, fmt.Errorf("cannot copy the YAML anchor %q, it contains itself", n.Anchor)
	}
	parents = append(parents, n)
	if n.Kind == yaml.AliasNode && n.Alias != nil {
		return cloneNode(n.Alias, parents...)
	}
	c := *n
	c.Anchor = ""
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		clone, err := cloneNode(child, parents...)
		if err != nil {
			return nil, err
		}
		c.Content[i] = clone
	}
	return &c, nil
}

// Includes resolve against the file holding them, so relative targets are rewritten when a node lands in another directory.
func rebaseIncludes(n *yaml.Node, fromDir, toDir string) {
	if fromDir == toDir || n == nil {
		return
	}
	rebase := func(v *yaml.Node) {
		target := strings.TrimSpace(v.Value)
		if target == "" || filepath.IsAbs(target) {
			return
		}
		if rel, err := filepath.Rel(toDir, filepath.Join(fromDir, target)); err == nil {
			v.Value = filepath.ToSlash(rel)
		}
	}

	if n.Kind == yaml.ScalarNode && isIncludeTag(n.Tag) {
		rebase(n)
	}
	for i, child := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 1 && isIncludeKeyNode(n.Content[i-1]) && child.Kind == yaml.ScalarNode {
			rebase(child)
			continue
		}
		rebaseIncludes(child, fromDir, toDir)
	}
}

func removeNode(nodes []*yaml.Node, index int) []*yaml.Node {
	return append(nodes[:index], nodes[index+1:]...)
}

// Removal is by index because repeated $include keys make removal by key name ambiguous.
func removeNodePair(nodes []*yaml.Node, keyIndex int) []*yaml.Node {
	if keyIndex < 0 || keyIndex+1 >= len(nodes) {
		return nodes
	}
	return append(nodes[:keyIndex], nodes[keyIndex+2:]...)
}

func validIndex[T any](items []T, index int) bool {
	return index >= 0 && index < len(items)
}

func pathWritable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

func orDefault(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

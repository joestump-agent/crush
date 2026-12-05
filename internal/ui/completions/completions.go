package completions

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/ordered"
	"github.com/sahilm/fuzzy"
)

const (
	minHeight = 1
	maxHeight = 10
	minWidth  = 10
	maxWidth  = 100

	tierExactName = iota
	tierPrefixName
	tierPathSegment
	tierFallback
)

// SelectionMsg is sent when a completion is selected.
type SelectionMsg[T any] struct {
	Value    T
	KeepOpen bool // If true, insert without closing.
}

// ClosedMsg is sent when the completions are closed.
type ClosedMsg struct{}

// CompletionItemsLoadedMsg is sent when files have been loaded for completions.
type CompletionItemsLoadedMsg struct {
	Files     []FileCompletionValue
	Resources []ResourceCompletionValue
}

// Trigger identifies which trigger character opened the completions popup.
type Trigger rune

const (
	// TriggerNone means the completions popup is closed.
	TriggerNone Trigger = 0
	// TriggerFile is the '@' file-mention trigger.
	TriggerFile Trigger = '@'
	// TriggerSkill is the '/' skill trigger (mid-prompt only; at the start
	// of an empty prompt '/' opens the commands dialog instead).
	TriggerSkill Trigger = '/'
)

// Completions represents the completions popup component.
type Completions struct {
	// Popup dimensions
	width  int
	height int

	// State
	open  bool
	query string

	// Key bindings
	keyMap KeyMap

	// List component
	list *list.FilterableList

	// Styling
	normalStyle  lipgloss.Style
	focusedStyle lipgloss.Style
	matchStyle   lipgloss.Style
	agentStyle   lipgloss.Style

	allItems []list.FilterableItem
	filtered []list.FilterableItem
}

type namePriorityRule struct {
	tier  int
	match func(pathLower, baseLower, stemLower, queryLower string) bool
}

var namePriorityRules = []namePriorityRule{
	{
		tier: tierExactName,
		match: func(_ string, baseLower, stemLower, queryLower string) bool {
			return baseLower == queryLower || stemLower == queryLower
		},
	},
	{
		tier: tierPrefixName,
		match: func(_ string, baseLower, _ string, queryLower string) bool {
			return strings.HasPrefix(baseLower, queryLower)
		},
	},
	{
		tier: tierPathSegment,
		match: func(pathLower, _ string, _ string, queryLower string) bool {
			return hasPathSegment(pathLower, queryLower)
		},
	},
}

// New creates a new completions component.
func New(normalStyle, focusedStyle, matchStyle, agentStyle lipgloss.Style) *Completions {
	l := list.NewFilterableList()
	l.SetGap(0)
	l.SetReverse(true)

	return &Completions{
		keyMap:       DefaultKeyMap(),
		list:         l,
		normalStyle:  normalStyle,
		focusedStyle: focusedStyle,
		matchStyle:   matchStyle,
		agentStyle:   agentStyle,
	}
}

// SetStyles updates the styles used when rendering completion items.
// Existing items are not restyled; subsequent SetItems calls pick up the
// new styles.
func (c *Completions) SetStyles(normalStyle, focusedStyle, matchStyle, agentStyle lipgloss.Style) {
	c.normalStyle = normalStyle
	c.focusedStyle = focusedStyle
	c.matchStyle = matchStyle
	c.agentStyle = agentStyle
	// Items loaded already copied the old styles.
	for _, item := range c.allItems {
		if ci, ok := item.(*CompletionItem); ok {
			ci.setStyles(normalStyle, focusedStyle, matchStyle)
		}
	}
}

// IsOpen returns whether the completions popup is open.
func (c *Completions) IsOpen() bool {
	return c.open
}

// Query returns the current filter query.
func (c *Completions) Query() string {
	return c.query
}

// Size returns the visible size of the popup.
func (c *Completions) Size() (width, height int) {
	visible := len(c.filtered)
	return c.width, min(visible, c.height)
}

// KeyMap returns the key bindings.
func (c *Completions) KeyMap() KeyMap {
	return c.keyMap
}

// Open opens the completions with file items from the filesystem. Files that
// hostFiles names, the host application's open files, are listed first. It
// is called off the UI goroutine.
func (c *Completions) Open(depth, limit int, hostFiles func() []string) tea.Cmd {
	return func() tea.Msg {
		var msg CompletionItemsLoadedMsg
		var wg sync.WaitGroup
		wg.Go(func() {
			msg.Files = loadFiles(depth, limit, hostFiles())
		})
		wg.Go(func() {
			msg.Resources = loadMCPResources()
		})
		wg.Wait()
		return msg
	}
}

// SetItems sets the files, MCP resources, and live dispatched agents
// (#313) and rebuilds the merged list.
func (c *Completions) SetItems(files []FileCompletionValue, resources []ResourceCompletionValue, agents []AgentCompletionValue) {
	items := make([]list.FilterableItem, 0, len(files)+len(resources)+len(agents))

	// Live agents lead: an @handle routes a message, so it outranks a
	// file path when both match what the user typed. The row carries the
	// robot glyph and the agent style so agents read as actors, not
	// paths; the sort key stays the bare "@handle" so name-priority
	// tiering still matches what the user typed after the @.
	for _, agent := range agents {
		name := "@" + agent.Handle
		display := styles.AgentIcon + " " + name
		text := display
		detailStart := -1
		if detail := flattenSkillDescription(agent.Detail); detail != "" {
			budget := maxWidth - 2 - ansi.StringWidth(display) - len(skillDetailSeparator)
			if budget >= minSkillDetailWidth {
				detailStart = len(display)
				text = display + skillDetailSeparator + ansi.Truncate(detail, budget, "…")
			}
		}
		item := NewCompletionItem(text, agent, c.agentStyle, c.focusedStyle, c.matchStyle)
		item = item.withDetail(detailStart, name)
		items = append(items, item)
	}

	// Add files.
	for _, file := range files {
		item := NewCompletionItem(
			file.Path,
			file,
			c.normalStyle,
			c.focusedStyle,
			c.matchStyle,
		)
		items = append(items, item)
	}

	// Add MCP resources.
	for _, resource := range resources {
		item := NewCompletionItem(
			resource.MCPName+"/"+cmp.Or(resource.Title, resource.URI),
			resource,
			c.normalStyle,
			c.focusedStyle,
			c.matchStyle,
		)
		items = append(items, item)
	}

	c.open = true
	c.query = ""
	c.allItems = items
	c.filtered = append([]list.FilterableItem(nil), items...)
	c.list.SetItems(c.filtered...)
	c.list.SetFilter("")
	c.list.Focus()

	c.width = maxWidth
	c.height = ordered.Clamp(len(items), int(minHeight), int(maxHeight))
	c.list.SetSize(c.width, c.height)
	c.list.SelectFirst()
	c.list.ScrollToSelected()

	c.updateSize()
}

// skillDetailSeparator sits between a skill's name and its description in
// the popup row.
const skillDetailSeparator = " - "

// minSkillDetailWidth is the smallest description tail worth showing. Below
// it the row is all ellipsis and the description only costs width, so long
// skill names simply render bare.
const minSkillDetailWidth = 12

// SetSkillItems sets skill items and opens the popup. Unlike files, skills
// are already in memory, so no async load is needed.
//
// Each row reads "/name - description", with the description truncated to
// whatever width the name leaves behind. The description is part of the
// item's text, so the fuzzy filter matches it too: typing "/pdf" finds a
// skill described as "extract text from PDFs" even if it is named
// "document-tools".
func (c *Completions) SetSkillItems(skills []SkillCompletionValue, prompts []PromptCompletionValue) {
	items := make([]list.FilterableItem, 0, len(skills)+len(prompts))
	// Prompts lead: they are server-qualified, so they cannot collide with a
	// skill name, and a user who typed "/gitea:" wants them first.
	for _, prompt := range prompts {
		items = append(items, c.completionRow("/"+prompt.Name, prompt.Description, prompt))
	}
	for _, skill := range skills {
		items = append(items, c.completionRow("/"+skill.Name, skill.Description, skill))
	}

	c.open = true
	c.query = ""
	c.allItems = items
	c.filtered = append([]list.FilterableItem(nil), items...)
	c.list.SetItems(c.filtered...)
	c.list.SetFilter("")
	c.list.Focus()

	c.width = maxWidth
	c.height = ordered.Clamp(len(items), int(minHeight), int(maxHeight))
	c.list.SetSize(c.width, c.height)
	c.list.SelectFirst()
	c.list.ScrollToSelected()

	c.updateSize()
}

// completionRow builds one "/name - description" row. The description is
// part of the item's text so the fuzzy filter matches it too: typing "/pdf"
// finds a skill described as "extract text from PDFs" even if it is named
// "document-tools", and the same holds for an MCP prompt's description.
func (c *Completions) completionRow(name, description string, value any) list.FilterableItem {
	text := name
	detailStart := -1
	if desc := flattenSkillDescription(description); desc != "" {
		// maxWidth is the popup's hard cap and renderItem reserves a cell of
		// padding on each side, so that is the real budget the name and
		// description share.
		budget := maxWidth - 2 - ansi.StringWidth(name) - len(skillDetailSeparator)
		if budget >= minSkillDetailWidth {
			detailStart = len(name)
			text = name + skillDetailSeparator + ansi.Truncate(desc, budget, "…")
		}
	}
	item := NewCompletionItem(text, value, c.normalStyle, c.focusedStyle, c.matchStyle)
	if detailStart >= 0 {
		item = item.withDetail(detailStart, name)
	}
	return item
}

// Close closes the completions popup.
func (c *Completions) Close() {
	c.open = false
}

// Filter filters the completions with the given query.
func (c *Completions) Filter(query string) {
	if !c.open {
		return
	}

	if query == c.query {
		return
	}

	c.query = query
	c.applyNamePriorityFilter(query)

	c.updateSize()
}

func (c *Completions) applyNamePriorityFilter(query string) {
	if query == "" {
		c.filtered = append([]list.FilterableItem(nil), c.allItems...)
		c.list.SetItems(c.filtered...)
		return
	}

	// Match against every item once and set the list items once, with the
	// final order. The list's own filter is bypassed: the popup renders the
	// list directly, so nothing re-filters it.
	matches := fuzzy.FindFrom(query, list.FilterableItemsSource(c.allItems))

	// Rank each match once up front rather than inside the comparator.
	type rankedItem struct {
		item list.FilterableItem
		tier int
	}
	queryLower := strings.ToLower(strings.TrimSpace(query))
	ranked := make([]rankedItem, len(matches))
	for i, match := range matches {
		item := c.allItems[match.Index]
		if ms, ok := item.(list.MatchSettable); ok {
			ms.SetMatch(match)
		}
		ranked[i] = rankedItem{item: item, tier: namePriorityTier(tierKey(item), queryLower)}
	}
	// Stable, so fuzzy score order is kept within a tier.
	slices.SortStableFunc(ranked, func(a, b rankedItem) int {
		return a.tier - b.tier
	})

	filtered := make([]list.FilterableItem, len(ranked))
	for i, r := range ranked {
		filtered[i] = r.item
	}
	c.filtered = filtered
	c.list.SetItems(c.filtered...)
}

// tierKey returns the string namePriorityTier should rank an item on. Items
// whose display text carries a trailing detail (skills, which append their
// description) expose the bare name via SortKey; everything else ranks on
// its filter text, which is the path.
func tierKey(item list.FilterableItem) string {
	if s, ok := item.(interface{ SortKey() string }); ok {
		return s.SortKey()
	}
	return item.Filter()
}

// flattenSkillDescription collapses a SKILL.md description onto one line.
// Frontmatter descriptions are frequently wrapped across several lines, and
// a popup row is exactly one.
func flattenSkillDescription(desc string) string {
	return strings.Join(strings.Fields(desc), " ")
}

func namePriorityTier(path, queryLower string) int {
	if queryLower == "" {
		return tierFallback
	}

	pathLower := strings.ToLower(path)
	baseLower := strings.ToLower(filepath.Base(strings.ReplaceAll(path, `\`, `/`)))
	stemLower := strings.TrimSuffix(baseLower, filepath.Ext(baseLower))
	for _, rule := range namePriorityRules {
		if rule.match(pathLower, baseLower, stemLower, queryLower) {
			return rule.tier
		}
	}
	return tierFallback
}

// hasPathSegment reports whether queryLower is one of the '/' or '\'
// separated segments of pathLower. Empty segments never match.
func hasPathSegment(pathLower, queryLower string) bool {
	if queryLower == "" {
		return false
	}
	for rest := pathLower; ; {
		i := strings.IndexAny(rest, `/\`)
		seg := rest
		if i >= 0 {
			seg = rest[:i]
		}
		if seg == queryLower {
			return true
		}
		if i < 0 {
			return false
		}
		rest = rest[i+1:]
	}
}

func (c *Completions) updateSize() {
	items := c.filtered
	start, end := c.list.VisibleItemIndices()
	width := 0
	for i := start; i <= end; i++ {
		item := c.list.ItemAt(i)
		if item == nil {
			continue
		}
		s := item.(interface{ Text() string }).Text()
		width = max(width, ansi.StringWidth(s))
	}
	c.width = ordered.Clamp(width+2, int(minWidth), int(maxWidth))
	c.height = ordered.Clamp(len(items), int(minHeight), int(maxHeight))
	c.list.SetSize(c.width, c.height)
	c.list.SelectFirst()
	c.list.ScrollToSelected()
}

// HasItems returns whether there are visible items.
func (c *Completions) HasItems() bool {
	return len(c.filtered) > 0
}

// Update handles key events for the completions.
func (c *Completions) Update(msg tea.KeyPressMsg) (tea.Msg, bool) {
	if !c.open {
		return nil, false
	}

	switch {
	case key.Matches(msg, c.keyMap.Up):
		c.selectPrev()
		return nil, true

	case key.Matches(msg, c.keyMap.Down):
		c.selectNext()
		return nil, true

	case key.Matches(msg, c.keyMap.UpInsert):
		c.selectPrev()
		return c.selectCurrent(true), true

	case key.Matches(msg, c.keyMap.DownInsert):
		c.selectNext()
		return c.selectCurrent(true), true

	case key.Matches(msg, c.keyMap.Select):
		return c.selectCurrent(false), true

	case key.Matches(msg, c.keyMap.Cancel):
		c.Close()
		return ClosedMsg{}, true
	}

	return nil, false
}

// selectPrev selects the previous item with circular navigation.
func (c *Completions) selectPrev() {
	items := c.filtered
	if len(items) == 0 {
		return
	}
	if !c.list.SelectPrev() {
		c.list.WrapToEnd()
	}
	c.list.ScrollToSelected()
}

// selectNext selects the next item with circular navigation.
func (c *Completions) selectNext() {
	items := c.filtered
	if len(items) == 0 {
		return
	}
	if !c.list.SelectNext() {
		c.list.WrapToStart()
	}
	c.list.ScrollToSelected()
}

// selectCurrent returns a command with the currently selected item.
func (c *Completions) selectCurrent(keepOpen bool) tea.Msg {
	items := c.filtered
	if len(items) == 0 {
		return nil
	}

	selected := c.list.Selected()
	if selected < 0 || selected >= len(items) {
		return nil
	}

	item, ok := items[selected].(*CompletionItem)
	if !ok {
		return nil
	}

	var msg tea.Msg
	switch item := item.Value().(type) {
	case SkillCompletionValue:
		msg = SelectionMsg[SkillCompletionValue]{
			Value:    item,
			KeepOpen: keepOpen,
		}
	case ResourceCompletionValue:
		msg = SelectionMsg[ResourceCompletionValue]{
			Value:    item,
			KeepOpen: keepOpen,
		}
	case FileCompletionValue:
		msg = SelectionMsg[FileCompletionValue]{
			Value:    item,
			KeepOpen: keepOpen,
		}
	case PromptCompletionValue:
		msg = SelectionMsg[PromptCompletionValue]{
			Value:    item,
			KeepOpen: keepOpen,
		}
	case AgentCompletionValue:
		msg = SelectionMsg[AgentCompletionValue]{
			Value:    item,
			KeepOpen: keepOpen,
		}
	default:
		// An unknown value type leaves the popup fully open. Closing
		// here would half-close it — the component stops rendering
		// while the model still believes it is open, and an empty
		// popup rect blanks the chat beneath until the next keypress.
		return nil
	}
	if !keepOpen {
		c.open = false
	}
	return msg
}

// Render renders the completions popup.
func (c *Completions) Render() string {
	if !c.open {
		return ""
	}

	items := c.filtered
	if len(items) == 0 {
		return ""
	}

	return c.list.List.Render()
}

// loadFiles lists the files under the working directory, with the open ones
// that are listed first, in the order given.
func loadFiles(depth, limit int, open []string) []FileCompletionValue {
	files, _, _ := fsext.ListDirectory(".", nil, depth, limit)
	slices.Sort(files)
	for i, file := range files {
		files[i] = filepath.ToSlash(filepath.Clean(file))
	}
	listed := make(map[string]bool, len(files))
	for _, file := range files {
		listed[file] = true
	}
	result := make([]FileCompletionValue, 0, len(files))
	added := make(map[string]bool, len(open))
	for _, path := range open {
		rel := relativePath(path)
		if listed[rel] && !added[rel] {
			added[rel] = true
			result = append(result, FileCompletionValue{Path: rel})
		}
	}
	for _, file := range files {
		if !added[file] {
			result = append(result, FileCompletionValue{Path: file})
		}
	}
	return result
}

// relativePath returns path relative to the working directory, with slashes,
// or "" when it is outside of it.
func relativePath(path string) string {
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(filepath.Clean(path))
	}
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(wd, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	return filepath.ToSlash(rel)
}

func loadMCPResources() []ResourceCompletionValue {
	var resources []ResourceCompletionValue
	for mcpName, mcpResources := range mcp.Resources() {
		for _, r := range mcpResources {
			resources = append(resources, ResourceCompletionValue{
				MCPName:  mcpName,
				URI:      r.URI,
				Title:    r.Name,
				MIMEType: r.MIMEType,
			})
		}
	}
	for mcpName, mcpTemplates := range mcp.ResourceTemplates() {
		for _, t := range mcpTemplates {
			resources = append(resources, ResourceCompletionValue{
				MCPName:  mcpName,
				URI:      t.URITemplate,
				Title:    t.Name,
				MIMEType: t.MIMEType,
			})
		}
	}
	return resources
}

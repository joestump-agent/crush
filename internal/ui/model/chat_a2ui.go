package model

import (
	a2ui "github.com/tmc/a2ui"

	"github.com/charmbracelet/crush/internal/ui/chat"
)

// Chat's A2UI surface support (#40, #45, #407): the read-only sweep and
// the MCP surface round-trip helpers, kept apart from upstream's chat.go.

// stampA2UIReadOnly applies the chat's read-only state to the given items
// (#407), so items added while the chat is read-only start out
// non-interactive instead of waiting for a flag sweep.
func (m *Chat) stampA2UIReadOnly(msgs []chat.MessageItem) {
	if !m.a2uiReadOnly {
		return
	}
	for _, msg := range msgs {
		if ro, ok := msg.(interface{ SetA2UIReadOnly(bool) }); ok {
			ro.SetA2UIReadOnly(true)
		}
	}
}

// SetA2UIReadOnly toggles read-only rendering of every A2UI surface the
// chat holds (#407): items currently in the list get the flag applied,
// and items set or appended while it is on inherit it.
func (m *Chat) SetA2UIReadOnly(readOnly bool) {
	m.a2uiReadOnly = readOnly
	for i := range m.list.Len() {
		if item, ok := m.list.ItemAt(i).(interface{ SetA2UIReadOnly(bool) }); ok {
			item.SetA2UIReadOnly(readOnly)
		}
	}
}

// RetireA2UISurface finds the assistant message holding the live A2UI
// surface with the given ID, reads its current field values, and retires the
// surface so the form cannot be re-submitted (#45). It reports the gathered
// values and whether a matching surface was found.
func (m *Chat) RetireA2UISurface(surfaceID string) (map[string]any, bool) {
	for i := range m.list.Len() {
		item, ok := m.list.ItemAt(i).(*chat.AssistantMessageItem)
		if !ok {
			continue
		}
		if values, ok := item.RetireA2UISurface(surfaceID); ok {
			return values, true
		}
	}
	return nil, false
}

// HasAssistantA2UISurface reports whether a live assistant-authored surface
// carries the given ID. Assistant items do not implement A2UISurfaceItem and
// are absent from the MCP provenance registry, so without this check a
// surface ID an assistant happens to share with an MCP server (both default
// to "default") resolves as MCP-owned and the user's submission is shipped
// to that server instead of starting an agent turn.
func (m *Chat) HasAssistantA2UISurface(surfaceID string) bool {
	for i := range m.list.Len() {
		item, ok := m.list.ItemAt(i).(*chat.AssistantMessageItem)
		if ok && item.HasLiveA2UISurface(surfaceID) {
			return true
		}
	}
	return false
}

// a2uiSurfaceItem locates the chat item holding the named MCP surface.
// Surface IDs are only unique within a server — invoking the same tool twice
// appends two items carrying the same ID — so the focused surface wins: that
// is the one the user is actually interacting with. Only when nothing is
// focused does it fall back to the first match.
func (m *Chat) a2uiSurfaceItem(surfaceID string) (chat.A2UISurfaceItem, bool) {
	var first chat.A2UISurfaceItem
	for i := range m.list.Len() {
		item, ok := m.list.ItemAt(i).(chat.A2UISurfaceItem)
		if !ok || !item.HasA2UISurface(surfaceID) {
			continue
		}
		if item.A2UISurfaceIsFocused(surfaceID) {
			return item, true
		}
		if first == nil {
			first = item
		}
	}
	return first, first != nil
}

// A2UISurfaceOwner returns the MCP server that served the named surface,
// resolved through the item that owns it rather than the global
// surfaceID-keyed registry, so two servers using the same surface ID cannot
// route each other's interactions.
func (m *Chat) A2UISurfaceOwner(surfaceID string) (string, bool) {
	item, ok := m.a2uiSurfaceItem(surfaceID)
	if !ok {
		return "", false
	}
	return item.A2UISurfaceOwner(surfaceID)
}

// A2UISurfaceFieldValues reads the named MCP surface's current input values,
// for building an a2ui_action context. It reports whether a tool item held
// the surface.
func (m *Chat) A2UISurfaceFieldValues(surfaceID string) (map[string]any, bool) {
	item, ok := m.a2uiSurfaceItem(surfaceID)
	if !ok {
		return nil, false
	}
	return item.ToolA2UIFieldValues(surfaceID), true
}

// ApplyA2UISurfaceUpdate feeds a batch of A2UI server messages back into the
// named MCP surface (the response to an a2ui_action round-trip). It reports
// whether the surface still has renderable state afterward — false means no
// item held it, or the server deleted it.
func (m *Chat) ApplyA2UISurfaceUpdate(surfaceID string, msgs []a2ui.ServerMessage) bool {
	item, ok := m.a2uiSurfaceItem(surfaceID)
	if !ok {
		return false
	}
	return item.ApplyToolA2UIUpdate(surfaceID, msgs)
}

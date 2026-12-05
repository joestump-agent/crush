package dialog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// ActionClose is a message to close the current dialog.
type ActionClose struct{}

// ActionQuit is a message to quit the application.
type ActionQuit = tea.QuitMsg

// ActionOpenDialog is a message to open a dialog.
type ActionOpenDialog struct {
	DialogID string
}

// ActionSelectSession is a message indicating a session has been selected.
type ActionSelectSession struct {
	Session session.Session
}

// ActionSelectModel is a message indicating a model has been selected.
type ActionSelectModel struct {
	Provider       catwalk.Provider
	Model          config.SelectedModel
	ModelType      config.SelectedModelType
	ReAuthenticate bool
}

// Messages for commands
type (
	ActionNewSession              struct{}
	ActionToggleHelp              struct{}
	ActionToggleCompactMode       struct{}
	ActionToggleThinking          struct{}
	ActionTogglePills             struct{}
	ActionExternalEditor          struct{}
	ActionToggleYoloMode          struct{}
	ActionToggleSysadminMode      struct{}
	ActionToggleNotifications     struct{}
	ActionSelectNotificationStyle struct {
		Style string
	}
	ActionToggleTransparentBackground struct{}
	ActionToggleMouseSupport          struct{}
	ActionSwitchTheme                 struct {
		Theme string
	}
	ActionPreviewTheme struct {
		Theme string
	}
	ActionRevertThemePreview  struct{}
	ActionPreviewThemePalette struct {
		Base    string
		Palette styles.Palette
	}
	ActionSaveThemePalette struct {
		Name    string
		Base    string
		Palette styles.Palette
	}
	ActionEditTheme struct {
		Name string
	}
	ActionRevertThemePalette    struct{}
	ActionRevertOverriddenTheme struct {
		Name string
	}
	ActionCreateTheme struct {
		Name string
		Base string
	}
	ActionRenameTheme struct {
		OldName string
		NewName string
	}
	ActionDeleteTheme struct {
		Name string
	}
	ActionInitializeProject struct{}
	ActionSummarize         struct {
		SessionID string
	}
	// ActionSelectReasoningEffort is a message indicating a reasoning effort
	// has been selected.
	ActionSelectReasoningEffort struct {
		Effort string
	}
	// ActionPermissionResponse carries the user's decision on a
	// permission request.
	ActionPermissionResponse struct {
		Permission permission.PermissionRequest
		Action     PermissionAction
	}
	// Messages for the integrated pinentry dialog.
	ActionPinentrySubmit struct {
		RequestID string
		Secret    string
	}
	ActionPinentryCancel struct {
		RequestID string
	}
	// Messages for the integrated SSH askpass dialog. The secret only
	// ever travels through ActionSSHSubmit to the workspace, mirroring
	// how the permission dialog resolves its requests.
	ActionSSHSubmit struct {
		RequestID string
		Secret    string
	}
	ActionSSHCancel struct {
		RequestID string
	}
	// ActionRunCustomCommand is a message to run a custom command.
	ActionRunCustomCommand struct {
		Content   string
		Arguments []commands.Argument
		Args      map[string]string // Actual argument values
		Skill     *skills.Skill     // Set when this is a skill command
	}
	// ActionAttachSkill is sent when a skill is selected from the commands
	// dialog to be attached to the conversation as a markdown attachment.
	ActionAttachSkill struct {
		ID   string
		Name string
	}
	// ActionRunMCPPrompt is a message to run a custom command.
	ActionRunMCPPrompt struct {
		Title       string
		Description string
		PromptID    string
		ClientID    string
		Arguments   []commands.Argument
		Args        map[string]string // Actual argument values
	}
	// ActionEnableDockerMCP is a message to enable Docker MCP.
	ActionEnableDockerMCP struct{}
	// ActionDisableDockerMCP is a message to disable Docker MCP.
	ActionDisableDockerMCP struct{}
	// ActionMCPReconnect reconnects (restarts) a single MCP server by name.
	// This re-resolves env vars (including OAuth/OIDC token refresh commands)
	// and is the mechanism for refreshing expired credentials.
	ActionMCPReconnect struct {
		ServerName string
	}
	// ActionMCPRefreshTools refreshes the tool list for a single MCP server.
	ActionMCPRefreshTools struct {
		ServerName string
	}
	// ActionMCPRefreshPrompts refreshes the prompt list for a single MCP server.
	ActionMCPRefreshPrompts struct {
		ServerName string
	}
	// ActionMCPRefreshResources refreshes the resource list for a single MCP server.
	ActionMCPRefreshResources struct {
		ServerName string
	}
	// ActionSkillsReload triggers a full skill re-discovery from disk.
	ActionSkillsReload struct{}
	// ActionReloadModelDiscovery triggers model re-discovery for custom
	// providers from the model selection dialog, picking up models that
	// appeared after startup (e.g. an `ollama pull`) without a restart.
	ActionReloadModelDiscovery struct{}
	// ActionSkillToggle toggles a skill's enabled/disabled state.
	ActionSkillToggle struct {
		SkillName string
	}
)

// Messages for MCP OAuth authentication dialog.
type (
	// ActionMCPAuthStarted is sent when the user approves authentication
	// for an MCP server. The UI should initiate the actual auth flow
	// using the provided context, which the dialog will cancel if the
	// user closes it.
	ActionMCPAuthStarted struct {
		Name string
		Ctx  context.Context
	}

	// ActionMCPAuthComplete is sent when MCP authentication succeeds.
	ActionMCPAuthComplete struct {
		Name string
	}

	// ActionMCPAuthErrored is sent when MCP authentication fails.
	ActionMCPAuthErrored struct {
		Name  string
		Error error
	}
)

// Messages for API key input dialog.
type (
	ActionChangeAPIKeyState struct {
		State APIKeyInputState
	}
)

// Messages for OAuth2 device flow dialog.
type (
	// ActionInitiateOAuth is sent when the device auth is initiated
	// successfully.
	ActionInitiateOAuth struct {
		DeviceCode      string
		UserCode        string
		ExpiresIn       int
		VerificationURL string
		Interval        int
	}

	// ActionCompleteOAuth is sent when the device flow completes successfully.
	ActionCompleteOAuth struct {
		Token *oauth.Token
	}

	// ActionOAuthErrored is sent when the device flow encounters an error.
	ActionOAuthErrored struct {
		Error error
	}

	// ActionCloseOAuth closes the OAuth dialog and runs the given cleanup
	// command, cancelling any in-flight authorization. It exists so a
	// dismissed dialog does not leave a poller or loopback listener
	// running in the background.
	ActionCloseOAuth struct {
		Cmd tea.Cmd
	}

	// ActionSelectAuthMethod is sent when the user picks how to
	// authenticate a provider that supports both OAuth and API keys.
	ActionSelectAuthMethod struct {
		Provider  catwalk.Provider
		Model     config.SelectedModel
		ModelType config.SelectedModelType
		UseOAuth  bool
	}
)

// ActionCmd represents an action that carries a [tea.Cmd] to be passed to the
// Bubble Tea program loop.
// ActionInsertMCPPrompt is a message to attach an MCP prompt to the prompt
// currently being composed, rather than running it as a whole turn the way
// ActionRunMCPPrompt does. It is produced by the inline "/" completion, where
// the user is mid-sentence and the prompt is one ingredient of their message.
type ActionInsertMCPPrompt struct {
	// Name is the server-qualified "server:prompt" form shown in the editor.
	Name     string
	MCPName  string
	PromptID string
	// Arguments the prompt declares; Args is what the user supplied.
	Arguments []commands.Argument
	Args      map[string]string
	// StartIndex is where the token replaces the trigger text in the
	// editor. It travels on the action because the completions popup — and
	// with it the model's own start index — is closed before this dialog
	// opens.
	StartIndex int
}

type ActionCmd struct {
	Cmd tea.Cmd
}

// ActionFilePickerSelected is a message indicating a file has been selected in
// the file picker dialog.
type ActionFilePickerSelected struct {
	Path string
}

// Cmd returns a command that reads the file at path and sends a
// [message.Attachement] to the program.
func (a ActionFilePickerSelected) Cmd() tea.Cmd {
	path := a.Path
	if path == "" {
		return nil
	}
	return func() tea.Msg {
		isFileLarge, err := common.IsFileTooBig(path, common.MaxAttachmentSize)
		if err != nil {
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  fmt.Sprintf("unable to read the file: %v", err),
			}
		}
		if isFileLarge {
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  "file too large, max 5MB",
			}
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  fmt.Sprintf("unable to read the file: %v", err),
			}
		}

		fileName := filepath.Base(path)
		mimeType, ok := common.SniffAttachmentMIME(content)
		if !ok {
			// Allowed by extension but the content sniffs as binary —
			// attaching would inline byte soup or send a file part
			// providers reject.
			return util.InfoMsg{
				Type: util.InfoTypeWarn,
				Msg:  fmt.Sprintf("%s looks binary (%s), not attaching", fileName, mimeType),
			}
		}

		return message.Attachment{
			FilePath: path,
			FileName: fileName,
			MimeType: mimeType,
			Content:  content,
		}
	}
}

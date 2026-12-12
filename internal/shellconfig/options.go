package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/shell"
)

// handleOption implements the `option` builtin.
//
// Usage: option <key> <value>
//
// Sets a single option field. The key is a kebab-case name; for list fields
// (context-path, disable-skill, etc.) each call appends to the list.
//
// "option reset <list-key>" wipes a list back to empty, dropping values set
// earlier in the script or via source. Values added after the reset are kept.
//
// Some config fields are phrased negatively (disable_metrics). Those are
// exposed positively — the user sets "metrics false" and it is stored as
// "disable_metrics true".
//
// Examples:
//
//	option data-directory .crush
//	option context-path .cursorrules
//	option reset skill-path
//	option metrics false
//	option debug true
//	option auto-lsp false
//	option request-timeout 300
//	option request-timeout 0
//	option a2a-listen 127.0.0.1:7443
//	option max-background-jobs 200
//	option pinentry-integrated false
//	option pinentry-cache-timeout 300
//	option coreutils turtle
//	option default-mode plan
//	option experimental client-server true
//	option cache-warming true
//	option cache-warming-interval 240
//
// Boolean shortcuts: for boolean fields, omitting the value sets it to true.
func handleOption(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: option <key> [value]")
	}

	key := args[1]
	o := b.section("options")

	if key == "ui" {
		return optionUI(o, args, stderr)
	}
	if key == "experimental" {
		return optionExperimental(o, args, stderr)
	}

	if key == "prompt" {
		return optionPrompt(o, args, stderr)
	}

	// "option reset <key>" wipes a list back to empty. Because the builder
	// applies operations in execution order, this is just an assignment:
	// values added after the reset are kept, earlier ones are dropped.
	if key == "reset" {
		if len(args) < 3 {
			return usage(stderr, "usage: option reset <list-key>")
		}
		target := args[2]
		spec, ok := optionSpecs[target]
		if !ok {
			return usage(stderr, fmt.Sprintf("option: unknown key %q", target))
		}
		if spec.kind != optList {
			return usage(stderr, fmt.Sprintf("option: reset only applies to list options, %q is not one", target))
		}
		o[spec.jsonKey] = []any{}
		slog.Info("Option list reset in shell config", "key", target)
		return nil
	}

	// Determine the value.
	var val string
	if len(args) >= 3 {
		val = args[2]
	}

	if key == "attribution-trailer-style" {
		if val == "" {
			return usage(stderr, "option: attribution-trailer-style requires a value")
		}
		switch val {
		case "none", "co-authored-by", "assisted-by":
		default:
			return usage(stderr, fmt.Sprintf("option: attribution-trailer-style expects none, co-authored-by, or assisted-by, got %q", val))
		}
		attribution := childMap(o, "attribution")
		if _, ok := attribution["generated_with"]; !ok {
			attribution["generated_with"] = true
		}
		attribution["trailer_style"] = val
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil
	}

	if key == "attribution-generated-with" {
		bv := true
		if val != "" {
			parsed, err := parseBool(val)
			if err != nil {
				return usage(stderr, fmt.Sprintf("option: attribution-generated-with expects true/false, got %q", val))
			}
			bv = parsed
		}
		childMap(o, "attribution")["generated_with"] = bv
		slog.Info("Option set in shell config", "key", key, "value", bv)
		return nil
	}

	if key == "dispatch-max-concurrent" {
		if val == "" {
			return usage(stderr, "option: dispatch-max-concurrent requires a value")
		}
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 {
			return usage(stderr, fmt.Sprintf("option: dispatch-max-concurrent expects a positive integer, got %q", val))
		}
		// Nested-section pattern (like option ui): the value lands under
		// options.dispatch, not beside the other flat option keys.
		childMap(o, "dispatch")["max_concurrent"] = n
		slog.Info("Option set in shell config", "key", key, "value", n)
		return nil
	}

	if key == "dispatch-default-agent" {
		if val == "" {
			return usage(stderr, "option: dispatch-default-agent requires a value")
		}
		// The id itself is validated at load, against the resolved
		// agents (#433): a bad default is a load error, not a shell
		// config error.
		childMap(o, "dispatch")["default_agent"] = val
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil
	}

	if key == "coreutils" {
		if val == "" {
			return usage(stderr, "option: coreutils requires a value")
		}
		switch shell.CoreutilsMode(val) {
		case shell.CoreutilsTurtle, shell.CoreutilsSystem, shell.CoreutilsAuto, shell.CoreutilsOff:
		default:
			return usage(stderr, fmt.Sprintf("option: coreutils expects turtle, system, auto, or off, got %q", val))
		}
		o["coreutils"] = val
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil
	}

	// The a2a-* keys write into the nested options.a2a block (#358),
	// the same nested-section pattern as dispatch-default-agent.
	if jsonKey, ok := a2aOptions[key]; ok {
		if val == "" {
			return usage(stderr, fmt.Sprintf("option: %s requires a value", key))
		}
		// The address and the files are validated at load, against the
		// working directory (#358): a bad value is a load error, not a
		// shell config error, exactly as it is for crush.json.
		childMap(o, "a2a")[jsonKey] = val
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil
	}

	if key == "default-mode" {
		switch val {
		case "normal", "yolo", "sysadmin", "plan":
		default:
			return usage(stderr, fmt.Sprintf("option: default-mode expects normal, yolo, sysadmin, or plan, got %q", val))
		}
		o["default_mode"] = val
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil
	}

	// The todo-*/dispatch-* keys write into the nested
	// options.todo_enforcement block, so they are a special case like
	// attribution-*, not entries in optionSpecs.
	if strings.HasPrefix(key, "todo-") || strings.HasPrefix(key, "dispatch-") {
		return handleTodoDispatchOption(key, val, o, stderr)
	}

	spec, ok := optionSpecs[key]
	if !ok {
		return usage(stderr, fmt.Sprintf("option: unknown key %q", key))
	}

	switch spec.kind {
	case optList:
		if val == "" {
			return usage(stderr, fmt.Sprintf("option: %s requires a value", key))
		}
		o[spec.jsonKey] = appendArr(o, spec.jsonKey, val)
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil

	case optBool:
		// If no value, default to true. Inverted keys store the negation,
		// so a positive key like "metrics" maps onto "disable_metrics".
		bv := true
		if val != "" {
			parsed, err := parseBool(val)
			if err != nil {
				return usage(stderr, fmt.Sprintf("option: %s expects true/false, got %q", key, val))
			}
			bv = parsed
		}
		if spec.inverted {
			bv = !bv
		}
		o[spec.jsonKey] = bv
		slog.Info("Option set in shell config", "key", key, "value", o[spec.jsonKey])
		return nil

	case optInt:
		if val == "" {
			return usage(stderr, fmt.Sprintf("option: %s requires a value", key))
		}
		n, err := strconv.Atoi(val)
		if err != nil {
			return usage(stderr, fmt.Sprintf("option: %s expects a number of seconds, got %q", key, val))
		}
		o[spec.jsonKey] = n
		slog.Info("Option set in shell config", "key", key, "value", n)
		return nil

	default: // optString
		if val == "" {
			return usage(stderr, fmt.Sprintf("option: %s requires a value", key))
		}
		o[spec.jsonKey] = val
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil
	}
}

// optionKind is the value type of a user-facing option key.
type optionKind int

const (
	optString optionKind = iota
	optBool
	optList
	optInt
)

// optionSpec describes one user-facing option key: the JSON field it writes,
// its value type, and (for booleans) whether the stored value is the inverse
// of what the user typed. Several config fields are phrased negatively
// (disable_metrics) but exposed positively (metrics), so "metrics false"
// stores "disable_metrics true".
type optionSpec struct {
	jsonKey  string
	kind     optionKind
	inverted bool
}

// optionSpecs maps user-facing kebab-case keys to their JSON field and type.
// This is the single source of truth for option key handling; the kind field
// drives parsing so there is no separate bool/list enumeration to drift out
// of sync.
//
// Not exhaustive by design: options with nested structure (option ui ...) or
// conditional logic (option attribution-...) are handled as special cases in
// handleOption above and do not appear here.
var optionSpecs = map[string]optionSpec{
	// Boolean fields (stored as-is).
	"debug":               {jsonKey: "debug", kind: optBool},
	"debug-lsp":           {jsonKey: "debug_lsp", kind: optBool},
	"auto-lsp":            {jsonKey: "auto_lsp", kind: optBool},
	"progress":            {jsonKey: "progress", kind: optBool},
	"pinentry-integrated": {jsonKey: "pinentry_integrated", kind: optBool},

	"cache-warming": {jsonKey: "cache_warming", kind: optBool},

	// Boolean fields exposed positively but stored as their negation.
	"metrics":              {jsonKey: "disable_metrics", kind: optBool, inverted: true},
	"auto-summarize":       {jsonKey: "disable_auto_summarize", kind: optBool, inverted: true},
	"provider-auto-update": {jsonKey: "disable_provider_auto_update", kind: optBool, inverted: true},
	"default-providers":    {jsonKey: "disable_default_providers", kind: optBool, inverted: true},
	"subagents":            {jsonKey: "disable_subagents", kind: optBool, inverted: true},

	// String fields.
	"notifications":  {jsonKey: "notifications", kind: optString},
	"data-directory": {jsonKey: "data_directory", kind: optString},
	"initialize-as":  {jsonKey: "initialize_as", kind: optString},

	// Integer fields.
	"request-timeout":        {jsonKey: "request_timeout", kind: optInt},
	"max-background-jobs":    {jsonKey: "max_background_jobs", kind: optInt},
	"pinentry-cache-timeout": {jsonKey: "pinentry_cache_timeout", kind: optInt},
	"cache-warming-interval": {jsonKey: "cache_warming_interval", kind: optInt},

	// List fields. Keys are singular because each call appends one value.
	"context-path":        {jsonKey: "context_paths", kind: optList},
	"global-context-path": {jsonKey: "global_context_paths", kind: optList},
	"skill-path":          {jsonKey: "skills_paths", kind: optList},
	"global-skill-path":   {jsonKey: "global_skills_paths", kind: optList},
	"disable-skill":       {jsonKey: "disabled_skills", kind: optList},
}

// a2aOptions maps the a2a-* keys to their field under options.a2a
// (#358): the A2A host's optional TLS-only TCP listener. Like the
// dispatch-* keys they write a nested block, so they are handled as a
// special case in handleOption rather than listed in optionSpecs.
var a2aOptions = map[string]string{
	"a2a-listen":    "listen",
	"a2a-tls-cert":  "tls_cert",
	"a2a-tls-key":   "tls_key",
	"a2a-client-ca": "client_ca",
}

// uiBoolKeys maps boolean "option ui" keys to their options.tui JSON keys.
var uiBoolKeys = map[string]string{
	"compact":     "compact_mode",
	"transparent": "transparent",
	"mouse":       "mouse",
	"nerd-fonts":  "nerd_fonts",
}

// optionPrompt implements "option prompt <name> <path>", pointing a built-in
// prompt at a replacement file. Unknown names are rejected later, by config
// validation, which owns the list of built-in prompts.
func optionPrompt(options map[string]any, args []string, stderr io.Writer) error {
	if len(args) != 4 {
		return usage(stderr, "usage: option prompt <name> <path>")
	}

	name, path := args[2], args[3]
	childMap(options, "prompts")[name] = path

	slog.Info("Prompt override set in shell config", "prompt", name, "path", path)
	return nil
}

// optionUI implements "option ui <key> <value>" for TUI-specific settings
// that live under options.tui rather than as top-level options.
func optionUI(options map[string]any, args []string, stderr io.Writer) error {
	if len(args) != 4 {
		return usage(stderr, "usage: option ui <compact|diff|transparent|mouse|nerd-fonts|scrollbar|working-dir-format|completions-max-depth|completions-max-items|exit-banner|app-name> <value>")
	}

	key := args[2]
	value := args[3]
	ui := childMap(options, "tui")

	switch key {
	case "diff":
		if value != "unified" && value != "split" {
			return usage(stderr, fmt.Sprintf("option ui diff expects unified or split, got %q", value))
		}
		ui["diff_mode"] = value
	case "scrollbar":
		if value != "default" && value != "always" && value != "never" {
			return usage(stderr, fmt.Sprintf("option ui scrollbar expects default, always, or never, got %q", value))
		}
		ui["scrollbar"] = value
	case "working-dir-format":
		value = strings.TrimSpace(value)
		if value == "" {
			return usage(stderr, "option ui working-dir-format requires a value, e.g. {user}@{host}:{cwd} ({cwd}, {user}, {host} placeholders)")
		}
		if !strings.Contains(value, "{cwd}") && !strings.Contains(value, "{user}") && !strings.Contains(value, "{host}") {
			return usage(stderr, fmt.Sprintf("option ui working-dir-format expects at least one of {cwd}, {user}, {host}, got %q", value))
		}
		ui["working_dir_format"] = value
	case "exit-banner":
		if value != "default" && value != "compact" && value != "none" {
			return usage(stderr, fmt.Sprintf("option ui exit-banner expects default, compact, or none, got %q", value))
		}
		ui["exit_banner"] = value
	case "completions-max-depth", "completions-max-items":
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			return usage(stderr, fmt.Sprintf("option ui %s expects a non-negative integer, got %q", key, value))
		}
		jsonKey := "max_depth"
		if key == "completions-max-items" {
			jsonKey = "max_items"
		}
		childMap(ui, "completions")[jsonKey] = parsed
	case "app-name":
		value = strings.TrimSpace(value)
		if value == "" {
			return usage(stderr, "option ui app-name requires a non-empty value")
		}
		ui["app_name"] = value
	default:
		jsonKey, ok := uiBoolKeys[key]
		if !ok {
			return usage(stderr, fmt.Sprintf("option ui: unknown key %q", key))
		}
		parsed, err := parseBool(value)
		if err != nil {
			return usage(stderr, fmt.Sprintf("option ui %s expects true/false, got %q", key, value))
		}
		ui[jsonKey] = parsed
	}

	slog.Info("UI option set in shell config", "key", key, "value", value)
	return nil
}

// todoDispatchKind is the value type of a todo-*/dispatch-* option key.
type todoDispatchKind int

const (
	todoDispatchBool todoDispatchKind = iota
	todoDispatchCount
	todoDispatchDuration
)

// todoDispatchOption describes one todo-*/dispatch-* key: the field it
// writes under options.todo_enforcement and how its value is parsed.
type todoDispatchOption struct {
	jsonKey string
	kind    todoDispatchKind
	// min is the smallest accepted count; a value below it is a load
	// error. todo-nudge-threshold requires at least 1 because 0 would
	// silently disable nudging; kill-after-nudges accepts 0 as "off".
	min int
}

// todoDispatchOptions maps the todo-*/dispatch-* keys to their field under
// options.todo_enforcement (#403). It is the single source of truth for
// these keys, handled as a special case in handleOption because they write
// a nested block rather than a top-level option.
var todoDispatchOptions = map[string]todoDispatchOption{
	"todo-nudge":             {jsonKey: "enabled", kind: todoDispatchBool},
	"todo-nudge-threshold":   {jsonKey: "nudge_threshold", kind: todoDispatchCount, min: 1},
	"todo-hard-gate":         {jsonKey: "hard_gate", kind: todoDispatchBool},
	"todo-kill-after-nudges": {jsonKey: "kill_after_nudges", kind: todoDispatchCount, min: 0},
	"dispatch-stall":         {jsonKey: "stall_window", kind: todoDispatchDuration},
	"dispatch-timeout":       {jsonKey: "hard_timeout", kind: todoDispatchDuration},
}

// handleTodoDispatchOption implements the todo-*/dispatch-* family. Every
// key writes into options.todo_enforcement. Durations accept a Go duration
// ("5m") or bare integer seconds; counts and durations both accept "off"
// for zero. Values are stored as whole seconds or integers, the forms the
// config's Duration and IntOrOff fields decode.
func handleTodoDispatchOption(key, val string, options map[string]any, stderr io.Writer) error {
	spec, ok := todoDispatchOptions[key]
	if !ok {
		return usage(stderr, fmt.Sprintf("option: unknown key %q", key))
	}
	target := childMap(options, "todo_enforcement")

	switch spec.kind {
	case todoDispatchBool:
		// Boolean shortcuts match the flat boolean keys: omitting the
		// value sets the field to true.
		bv := true
		if val != "" {
			parsed, err := parseBool(val)
			if err != nil {
				return usage(stderr, fmt.Sprintf("option: %s expects true, false, on, or off, got %q", key, val))
			}
			bv = parsed
		}
		target[spec.jsonKey] = bv
		slog.Info("Option set in shell config", "key", key, "value", bv)
		return nil

	case todoDispatchCount:
		if val == "" {
			return usage(stderr, fmt.Sprintf("option: %s requires a value", key))
		}
		n, err := parseCountOrOff(val)
		if err != nil {
			return usage(stderr, fmt.Sprintf("option: %s: %v", key, err))
		}
		if n < spec.min {
			return usage(stderr, fmt.Sprintf("option: %s must be at least %d, got %d", key, spec.min, n))
		}
		target[spec.jsonKey] = n
		slog.Info("Option set in shell config", "key", key, "value", n)
		return nil

	default: // todoDispatchDuration
		if val == "" {
			return usage(stderr, fmt.Sprintf("option: %s requires a value", key))
		}
		duration, err := parseSecondsOrOff(val)
		if err != nil {
			return usage(stderr, fmt.Sprintf("option: %s: %v", key, err))
		}
		target[spec.jsonKey] = durationJSONValue(duration)
		slog.Info("Option set in shell config", "key", key, "value", duration.String())
		return nil
	}
}

// parseCountOrOff parses a count option value: the string "off" is zero,
// anything else must be a non-negative integer.
func parseCountOrOff(val string) (int, error) {
	if strings.EqualFold(val, "off") {
		return 0, nil
	}
	n, err := strconv.Atoi(val)
	if err != nil {
		return 0, fmt.Errorf("expects an integer or off, got %q", val)
	}
	if n < 0 {
		return 0, fmt.Errorf("expects a non-negative integer or off, got %d", n)
	}
	return n, nil
}

// durationJSONValue renders a parsed duration the way the config's
// Duration knob round-trips a JSON value: whole seconds as the bare
// legacy number, anything finer as a Go duration string, which loses
// nothing. Storing the same form a crush.json value takes keeps a
// crushrc option and its JSON equivalent decoding identically, down to
// sub-second values, which would otherwise truncate to zero and
// silently disable the knob.
func durationJSONValue(d time.Duration) any {
	if d == 0 {
		return 0
	}
	if d%time.Second == 0 {
		return int(d / time.Second)
	}
	return d.String()
}

// parseSecondsOrOff parses a duration option value: the string "off" is
// zero, a bare integer is seconds, anything else is a Go duration string.
func parseSecondsOrOff(val string) (time.Duration, error) {
	if strings.EqualFold(val, "off") {
		return 0, nil
	}
	if n, err := strconv.Atoi(val); err == nil {
		if n < 0 {
			return 0, fmt.Errorf("expects a non-negative number of seconds or off, got %d", n)
		}
		return time.Duration(n) * time.Second, nil
	}
	d, err := time.ParseDuration(val)
	if err != nil {
		return 0, fmt.Errorf("expects a duration (5m), a number of seconds (300), or off, got %q", val)
	}
	if d < 0 {
		return 0, fmt.Errorf("expects a non-negative duration, got %q", val)
	}
	return d, nil
}

// optionExperimental implements "option experimental <key> <value>" for
// unfinished features that live under options.experimental.
func optionExperimental(options map[string]any, args []string, stderr io.Writer) error {
	if len(args) != 4 {
		return usage(stderr, "usage: option experimental <client-server|server-ready-timeout|server-idle-timeout|server-detach-grace> <value>")
	}

	key := args[2]
	value := args[3]
	exp := childMap(options, "experimental")

	switch key {
	case "client-server":
		parsed, err := parseBool(value)
		if err != nil {
			return usage(stderr, fmt.Sprintf("option experimental %s expects true/false, got %q", key, value))
		}
		exp["client_server"] = parsed
	case "server-ready-timeout", "server-idle-timeout", "server-detach-grace":
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			return usage(stderr, fmt.Sprintf("option experimental %s expects a non-negative number of seconds, got %q", key, value))
		}
		exp[strings.ReplaceAll(key, "-", "_")] = parsed
	default:
		return usage(stderr, fmt.Sprintf("option experimental: unknown key %q", key))
	}

	slog.Info("Experimental option set in shell config", "key", key, "value", value)
	return nil
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean %q", s)
	}
}

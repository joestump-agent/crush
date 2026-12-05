package agent

import (
	"cmp"
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/dispatch"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/skills"
)

// DispatchHost is the A2A protocol boundary every dispatch runs behind
// (#70, #71): it serves the dispatch on the process host and drives the
// served task's initial run over the A2A client. One interface, one
// production implementation (a2a.ServerFactory), and — since #347 — one
// execution path: a coordinator with no host refuses dispatches at the
// tool, and a host whose server fails to start fails the dispatch. The
// interface keeps the dependency direction one-way — internal/a2a
// imports internal/agent for the Executor's runner, so the agent
// package only ever sees this interface; tests substitute fakes through
// it.
type DispatchHost interface {
	// StartDispatchServer stands up the A2A server for one dispatch on
	// the process host and returns its endpoint, the AgentCard to stamp
	// on the registry entry (opaque here), and the stop function the
	// dispatch run defers.
	StartDispatchServer(ctx context.Context, params DispatchServerParams) (endpoint string, card any, stop func(), err error)

	// StreamDispatch sends the dispatch prompt to the served dispatch and
	// returns its terminal outcome.
	StreamDispatch(ctx context.Context, params DispatchTransportParams) (DispatchTransportOutcome, error)
}

// DispatchServerParams is one dispatch's slice of the A2A server (#70):
// what to serve, on which session, and where its card's identity comes
// from. Todos is spelled structurally so the agent package stays
// import-clean of internal/a2a; the production value is the dispatch
// registry's todo collector.
type DispatchServerParams struct {
	// DispatchID is the registry entry's id the served dispatch answers
	// as (#346): the process host routes /agents/<DispatchID> to it.
	DispatchID string
	// SessionID is the ephemeral task session backing the dispatch.
	SessionID string
	// Runner is the dispatched agent itself.
	Runner SessionAgent
	// Diff collects the completion artifact (the workspace diff).
	Diff func(ctx context.Context) (string, error)
	// Todos streams per-session progress snapshots for
	// TaskStatusUpdateEvents (#174).
	Todos interface {
		SubscribeSessionTodos(ctx context.Context, sessionID string) <-chan dispatch.TodoSnapshot
	}
	// Name is the card's agent name — the dispatch's assigned handle.
	Name string
	// Description is the card's one-line description — the dispatch's
	// role.
	Description string
	// Skills are the skills the dispatch was given.
	Skills []*skills.Skill
	// Call is the template every served turn runs with (#71): the
	// dispatch's full call shaping — model options, token budget,
	// content width, NonInteractive — with the prompt overridden per
	// message. Without it the server's executor runs a minimal call,
	// which is enough for tests, not for a production dispatched turn.
	Call SessionAgentCall
	// InactivityTimeout is the A2A-level backstop (#360): a served run
	// that yields no events for this long is ended with a Failed status
	// carrying the reason. 0 disables it.
	InactivityTimeout time.Duration
	// CancelReason reports why the dispatched run was killed (#316), for
	// the Canceled status an out-of-band cancel emits (#342). Nil-safe:
	// the production value is the run's kill reason, and a nil func or
	// an empty string falls back to "canceled".
	CancelReason func() string
	// Usage reads the dispatched session's final usage once its run has
	// ended (#364): the totals the executor attaches to the terminal
	// status under the usage/v1 extension. Nil-safe — a nil func simply
	// emits no usage metadata.
	Usage func(ctx context.Context) (Usage, error)
	// Questions is the dispatched agent's own question service (#352),
	// the one its question tool asks through: the served executor parks
	// the run in input-required on each question and resolves it with
	// the answer. Nil when the agent has no question tool.
	Questions question.Service
	// Listed puts the served dispatch on the host's agent index (#421),
	// the surface a UI watches dispatched agents through. Dispatches are
	// listed; sub-agent turns, which no UI addresses, are not.
	Listed bool
	// ParentSessionID is the session the dispatch was created from
	// (#399), carried on the index so a UI scopes it to the session it
	// shows.
	ParentSessionID string
	// Permissions is the dispatched agent's scoped permission service
	// (#353), the one its tools request approval through: the served
	// executor parks the run in input-required on each request that
	// reaches a prompt and resolves it with the decision. Nil for a run
	// whose tools share the parent's own service.
	Permissions permission.Service
}

// DispatchTransportParams is one dispatch's slice of the A2A client
// (#71): where to send it and what to say. Card is the registry entry's
// opaque AgentCard — the transport owns its concrete type.
type DispatchTransportParams struct {
	Endpoint string
	Card     any
	Prompt   string
	// ContextID is the A2A context the initial task belongs to (#350):
	// the dispatch's task session ID, sent as Message.ContextID. The
	// served agent binds this context for the run's lifetime, so the
	// task, its steering (#351), and its logs all address one context.
	// Required.
	ContextID string
	// OnTask, when set, receives the served task's ID once the stream's
	// first event names it (#349): the task outlives a dropped stream,
	// and with the ID the coordinator can stamp the registry entry so
	// the run stays recoverable (tasks/resubscribe, tasks/get) and
	// answerable after the fact. Called at most once. Nil-safe.
	OnTask func(taskID string)
	// OnInputRequired answers a question the served agent parked its run
	// on (#352): the transport calls it when the task enters
	// input-required, sends the answer on the same task, and keeps
	// consuming until a terminal state. An error means no answer is
	// coming; the transport cancels the parked task with the error's
	// text as the reason. Nil answers with UnattendedQuestionAnswer.
	OnInputRequired func(ctx context.Context, req QuestionRequest) (QuestionAnswer, error)
	// OnPermissionRequired decides a permission request the served agent
	// parked its run on (#353): the transport calls it when the task
	// enters input-required with a permissions/v1 payload, sends the
	// decision on the same task, and keeps consuming. An error means no
	// decision is coming; the transport cancels the parked task with the
	// error's text as the reason. Nil denies every request.
	OnPermissionRequired func(ctx context.Context, req PermissionPrompt) (bool, error)
}

// GetDispatchTaskParams is one A2A task query (#349): the served
// dispatch's endpoint and card, plus the task ID the transport reported
// through DispatchTransportParams.OnTask. Card is the registry entry's
// opaque AgentCard — the transport owns its concrete type.
type GetDispatchTaskParams struct {
	Endpoint string
	Card     any
	TaskID   string
}

// DispatchCancelParams is one A2A task cancel (#348): the served
// dispatch's endpoint, card, and task ID, plus the reason the run is
// being killed. The reason rides the request as declared metadata and
// comes back on the terminal Canceled status message. Card is the
// registry entry's opaque AgentCard — the transport owns its concrete
// type.
type DispatchCancelParams struct {
	Endpoint string
	Card     any
	TaskID   string
	Reason   string
}

// DispatchCanceler is the cancel half of the A2A client seam (#348):
// route one dispatched run's kill through the protocol's tasks/cancel,
// carrying the kill reason, instead of the in-process SessionAgent
// cancel an out-of-process agent (#72/#73) could never see. Implemented
// by the same a2a host that streams and serves the dispatch;
// coordinators assert to it and fall back to the direct cancel when the
// wired host does not implement it.
type DispatchCanceler interface {
	// CancelDispatch sends one tasks/cancel for the served dispatch.
	// It returns once the server accepted the cancel; the run's actual
	// termination is observed on the stream, not here.
	CancelDispatch(ctx context.Context, params DispatchCancelParams) error
}

// AgentDefinitionCard is one agent definition's stable card (#392): the
// identity the per-process A2A host publishes for it, one card per
// agent, whether or not the definition's entry point routes its turns
// through the runtime yet. ID is the definition's config id ("coder",
// "plan", "task", "worker", or a user-defined one) and doubles as the
// card's route — /agents/<ID> — on the process host.
type AgentDefinitionCard struct {
	ID          string
	Name        string
	Description string
}

// AgentCatalog is the card-listing half of the A2A host (#392):
// publish one stable card per agent definition on the per-process
// host. Implemented by the production a2a.ServerFactory; coordinators
// assert to it and skip publishing when the wired host does not
// implement it — the seam's test fakes mostly don't.
type AgentCatalog interface {
	// PublishAgentDefinition serves the definition's card at
	// /agents/<ID>. Publishing an already-published ID is a no-op.
	PublishAgentDefinition(ctx context.Context, card AgentDefinitionCard) error
}

// DispatchTaskStatus is the observed state of one dispatched task
// (#349). Status is "working" while the task is still in flight and
// otherwise the terminal outcome vocabulary — "completed", "failed",
// "canceled", the same tokens DispatchTransportOutcome.Status carries.
// Text is the task status' message when one arrived.
type DispatchTaskStatus struct {
	Status string
	Text   string
}

// DispatchSteerParams is one mid-run steer (#351): the served dispatch's
// endpoint and card, the A2A context to deliver on — the dispatch's task
// session — the message text, and the running task's ID when the registry
// knows it, sent as the message's ReferenceTasks. Card is the registry
// entry's opaque AgentCard — the transport owns its concrete type.
type DispatchSteerParams struct {
	Endpoint string
	Card     any
	// ContextID is the A2A context the steer is delivered on (#350):
	// the dispatch's task session ID, sent as Message.ContextID. The
	// served executor resolves it to the running agent and enqueues
	// the message. Required.
	ContextID string
	Text      string
	// Attachments ride along exactly like a typed prompt's: the editor's
	// pasted images, files and long pastes (#414). They cross the wire
	// as parts and come back as the steer call's attachments.
	Attachments []message.Attachment
	// ReferenceTaskIDs, when non-empty, names the dispatch's running
	// task so protocol clients can correlate the steer with it. The
	// served executor treats them as advisory.
	ReferenceTaskIDs []string
}

// DispatchSteerOutcome is the result of one steer delivery, in transport
// vocabulary. Status is "working" once the served agent accepted the
// message into its queue — delivery succeeded, the reply streams back on
// the dispatch's own surfaces — "rejected" when the agent refused it (the
// run is over), and "failed" when the agent ended before consuming an
// accepted message. Text carries the served side's reason for
// rejected/failed.
type DispatchSteerOutcome struct {
	Status string
	Text   string
	// Reason is the served agent's typed reason for refusing the steer
	// (#398), from the steer-refusals/v1 extension on its Rejected
	// status: SteerRefusalNotReady while the run is live but cannot take
	// the message yet. Empty for a plain refusal, such as a run that
	// ended.
	Reason string
}

// SteerRefusalNotReady is the reason a served agent gives for a steer it
// would not enqueue while its run is still live (#398): the run has
// started but its session is not taking messages yet, or is between the
// run and a context compaction. The message can be sent again in a
// moment; the run has not ended.
const SteerRefusalNotReady = "not_ready"

// SteerRefusal is the statically typed payload of the steer-refusals/v1
// extension (#398): why a served agent refused a steer, carried in the
// steer task's Rejected status metadata.
type SteerRefusal struct {
	Reason string `json:"reason"`
}

// UndeliveredSteers is the statically typed payload of the
// undelivered-steers/v1 extension (#398): the text of every steer the
// served agent accepted but never consumed, carried in the dispatch's
// terminal status metadata.
type UndeliveredSteers struct {
	Steers []string `json:"steers"`
}

// DispatchSteerer is the steering half of the A2A client seam (#351):
// deliver a mid-run message to a served dispatch as a protocol message
// on the dispatch's running context, instead of the in-process enqueue
// an out-of-process agent could never receive. Implemented by the same
// a2a host that streams and serves the dispatch; coordinators assert to
// it the way they do to [DispatchCanceler].
type DispatchSteerer interface {
	// SteerDispatch sends one steer and returns once the served agent
	// accepted it (Status "working") or refused it. The stream's tail —
	// the steer task's own terminal state — is consumed by the
	// implementation and logged, never surfaced here: the steer's reply
	// arrives on the dispatch's own surfaces, not on this call.
	SteerDispatch(ctx context.Context, params DispatchSteerParams) (DispatchSteerOutcome, error)
}

// DispatchTransportOutcome is the terminal outcome of one A2A-driven
// dispatch, in transport vocabulary; the coordinator maps it onto the
// DispatchResult. Status is one of "completed", "failed", "canceled".
// Text is the agent's final message (findings, or the failure reason).
// Diff is the reassembled diff artifact when one arrived. DiffError is
// the capture error the remote agent put on the wire (#361) — it
// replaces the stage-1 in-process re-diff. DiffTruncated marks a
// reassembled diff that was cut at the client's byte cap. WorkingEvents
// counts the non-terminal progress events observed on the wire —
// consumed, not re-published: in-process the agent block renders from
// the todo collector, and this count is the seam #72/#73 pick up.
// TodoProgress carries the typed todo progress decoded from the
// declared todos/v1 extension metadata, when the remote agent declared
// and emitted it.
type DispatchTransportOutcome struct {
	Status        string
	Text          string
	Diff          string
	DiffError     string
	DiffTruncated bool
	WorkingEvents int
	// TodoProgress is the decoded todo progress from the dispatch's
	// TaskStatusUpdateEvent metadata (extension
	// https://crush.charm.land/ext/todos/v1), from the last progress
	// event that carried it. Nil when the agent did not declare the
	// extension, never emitted it, or emitted a value that failed to
	// decode — a malformed extension value is logged and dropped, not a
	// stream failure.
	TodoProgress *TodoProgress
	// Usage is the decoded usage, cost and trace context (#364) from
	// the dispatch's terminal TaskStatusUpdateEvent metadata (extension
	// https://crush.charm.land/ext/usage/v1). Nil when the remote agent
	// did not declare the extension, never emitted it, or emitted a
	// value that failed to decode — a dispatch whose usage is missing
	// leaves the parent session's cost untouched.
	Usage *Usage
	// UndeliveredSteers are the steers the served agent accepted but
	// never consumed before its run ended (#398), decoded from the
	// terminal TaskStatusUpdateEvent metadata (extension
	// https://crush.charm.land/ext/undelivered-steers/v1). Empty when
	// every steer was consumed or the agent did not declare it.
	UndeliveredSteers []string
}

// TodoItem is one entry of the todos/v1 extension's todo list, the
// transport-vocabulary mirror of session.Todo with camelCase field
// names: the A2A wire format is lowerCamelCase (TCK DM-SERIAL-001),
// while session.Todo's local persistence keeps its own snake_case tags.
type TodoItem struct {
	Content    string `json:"content"`
	Status     string `json:"status"`
	ActiveForm string `json:"activeForm"`
}

// TodoProgress is the statically typed payload the todos/v1 extension
// carries in TaskStatusUpdateEvent metadata: the in-progress todo, an
// N/M completed count, and the full structured todo list, so a consumer
// renders a checklist without parsing the message prose.
type TodoProgress struct {
	// Current is the in-progress todo's active form when set, its
	// content otherwise. Empty when no todo is in progress.
	Current string `json:"current"`
	// Completed and Total count the todos.
	Completed int `json:"completed"`
	Total     int `json:"total"`
	// Todos is the full structured todo list.
	Todos []TodoItem `json:"todos"`
}

// Usage is the statically typed payload the usage/v1 extension carries in
// a dispatch's terminal TaskStatusUpdateEvent metadata (#364): the child
// session's token totals and cost, the model that ran, and the W3C trace
// ID of the parent turn that drove the dispatch, so a consumer — in
// process today, remote with #72/#73 — can account for the run and
// correlate its logs across hops.
type Usage struct {
	// Model is the model ID the dispatched agent ran on.
	Model string `json:"model"`
	// Provider is the provider ID the dispatched agent ran on.
	Provider string `json:"provider"`
	// PromptTokens and CompletionTokens are the child session's totals.
	PromptTokens     int64 `json:"promptTokens"`
	CompletionTokens int64 `json:"completionTokens"`
	// Cost is the child session's total cost.
	Cost float64 `json:"cost"`
	// TraceID is the trace-id segment of the W3C traceparent the parent
	// sent with the dispatch call. Empty when the call carried none.
	TraceID string `json:"traceId"`
}

// QuestionRequest is the statically typed payload of the questions/v1
// extension (#352): a dispatched agent's question — the question.Request
// fields — carried as a DataPart on the input-required status message
// that parks the run, so the parent renders it without parsing prose.
type QuestionRequest question.Request

// QuestionAnswer is the statically typed payload of the answers/v1
// extension (#352): the answers to a parked question, carried as a
// DataPart on the follow-up message to the same task. Each answer names
// the question it answers by ID.
type QuestionAnswer struct {
	Answers []question.Answer `json:"answers"`
}

// PermissionPrompt is the statically typed payload of the permissions/v1
// extension (#353): a dispatched agent's permission request, carried as a
// DataPart on the input-required status message that parks its run. It is
// the wire shape the client/server API already uses, whose JSON decoding
// restores each tool's typed params by tool name, so the parent's approval
// dialog renders a request that crossed the wire like a local one.
type PermissionPrompt = proto.PermissionRequest

// PermissionDecision is the statically typed payload of the
// permission-decisions/v1 extension (#353): the verdict on a parked
// permission request, carried as a DataPart on the follow-up message to
// the same task. Anything but an explicit allow denies.
type PermissionDecision struct {
	Allow bool `json:"allow"`
}

// NoInteractiveUserAnswer is what a dispatched agent's question is
// answered with when no one can answer it (#352): the parent is not
// interactive, or the transport has no question handler.
const NoInteractiveUserAnswer = "no interactive user; proceed with your best judgment"

// UnattendedQuestionAnswer answers every question in req with
// NoInteractiveUserAnswer as free text, so the dispatched agent carries
// on instead of waiting for a user who is not there.
func UnattendedQuestionAnswer(req QuestionRequest) QuestionAnswer {
	return freeTextAnswer(req, NoInteractiveUserAnswer)
}

// freeTextAnswer answers every question in req with text.
func freeTextAnswer(req QuestionRequest, text string) QuestionAnswer {
	answers := make([]question.Answer, len(req.Questions))
	for i, q := range req.Questions {
		answers[i] = question.Answer{QuestionID: q.ID, FillInText: text}
	}
	return QuestionAnswer{Answers: answers}
}

// traceparentCtxKey is the context key the parent's dispatch turn stores
// the W3C traceparent under; the A2A client's interceptor (in the a2a
// package) reads it and sends the value as the traceparent request
// header on every call (#364).
type traceparentCtxKey struct{}

// WithTraceparent returns a context carrying the W3C traceparent header
// value the A2A client sends with every dispatch call (#364).
func WithTraceparent(ctx context.Context, traceparent string) context.Context {
	return context.WithValue(ctx, traceparentCtxKey{}, traceparent)
}

// TraceparentFromContext returns the W3C traceparent carried by ctx, or
// the empty string when there is none.
func TraceparentFromContext(ctx context.Context) string {
	tp, _ := ctx.Value(traceparentCtxKey{}).(string)
	return tp
}

// NewTraceparent generates a valid W3C traceparent — version 00, a
// random trace ID and span ID, the sampled flag — for one parent turn's
// dispatch call (#364).
func NewTraceparent() (string, error) {
	var traceID, spanID [16]byte
	if _, err := cryptorand.Read(traceID[:]); err != nil {
		return "", fmt.Errorf("generate trace id: %w", err)
	}
	if _, err := cryptorand.Read(spanID[:8]); err != nil {
		return "", fmt.Errorf("generate span id: %w", err)
	}
	return fmt.Sprintf("00-%s-%s-01", hex.EncodeToString(traceID[:]), hex.EncodeToString(spanID[:8])), nil
}

// TraceIDFromTraceparent returns the trace-id segment of a W3C
// traceparent, lowercased: the correlation key between a parent turn
// and the dispatched run's server-side logs and usage (#364). The empty
// string for anything that does not parse.
func TraceIDFromTraceparent(traceparent string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(traceparent)), "-")
	if len(parts) != 4 || parts[0] != "00" || len(parts[1]) != 32 || len(parts[2]) != 16 {
		return ""
	}
	if !isHex(parts[1]) || !isHex(parts[2]) {
		return ""
	}
	return parts[1]
}

func isHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Transport status tokens (#71), spelled identically to the a2a
// package's — the mapping in dispatchNaturalOutcomeFromTransport keys on them.
const (
	transportStatusCompleted = "completed"
	transportStatusFailed    = "failed"
	transportStatusCanceled  = "canceled"
)

// Steer outcome status tokens (#351), the vocabulary of
// [DispatchSteerOutcome.Status].
const (
	steerStatusWorking   = "working"
	steerStatusRejected  = "rejected"
	steerStatusFailed    = "failed"
	steerStatusCompleted = "completed"
)

// dispatchNaturalOutcomeFromTransport maps an A2A transport outcome onto
// the path-neutral natural outcome (#343), mirroring the direct path's
// semantics: completed carries its findings and diff, failed and
// canceled become a run error carrying the transport's text — parity
// with the direct path, where a canceled run records failed; StatusKilled
// is reserved for wander kill (#316) — the in-process kill state is the
// first witness, and a terminal Canceled whose status message is a kill
// reason (#348, a kill this process never recorded) maps through the
// same kill assembly. A loop stop arrives as the kill
// state's tool-loop reason, recorded in-process by the served agent's
// observer. The diff comes from the wire only (#361): a capture error
// arrives as the outcome's DiffError and maps onto the same "(diff
// unavailable: ...)" summary the direct path produces, an arrived diff
// is used as-is, and nothing on the wire means "(no changes)" — there is
// no in-process re-diff.
func dispatchNaturalOutcomeFromTransport(outcome DispatchTransportOutcome) dispatchNaturalOutcome {
	natural := dispatchNaturalOutcome{}
	switch {
	case outcome.DiffError != "":
		natural.diff = func(context.Context) (string, error) {
			return "", errors.New(outcome.DiffError)
		}
	case outcome.Diff != "":
		natural.diff = func(context.Context) (string, error) {
			return outcome.Diff, nil
		}
	default:
		natural.diff = func(context.Context) (string, error) {
			return "", nil
		}
	}
	natural.undeliveredSteers = outcome.UndeliveredSteers
	switch outcome.Status {
	case transportStatusCompleted:
		natural.completed = true
		natural.findings = outcome.Text
	case transportStatusCanceled:
		if isKillReason(outcome.Text) {
			natural.killReason = outcome.Text
		}
		natural.runErr = fmt.Errorf("dispatch canceled: %s", cmp.Or(outcome.Text, "no reason given"))
	default:
		natural.runErr = errors.New(cmp.Or(outcome.Text, "dispatch failed without a reason"))
	}
	return natural
}

// isKillReason reports whether text is one of the kill reasons
// (#316) a terminal Canceled status can carry over the wire (#348).
func isKillReason(text string) bool {
	switch text {
	case dispatch.ReasonIgnoredNudges,
		dispatch.ReasonStalledTodos,
		dispatch.ReasonToolLoop,
		dispatch.ReasonHardTimeout,
		dispatch.ReasonCanceled,
		dispatch.ReasonShutdown:
		return true
	}
	return false
}

// runDispatchOverTransport drives one dispatch through the A2A client
// (#71): the served endpoint is read from the registry entry the server
// stamped, the prompt goes out as a streaming message, and the SSE
// stream runs to its terminal state. This is the only execution path
// (#347): a dispatch with no wired host or no endpoint on its registry
// entry cannot run, and assembles as failed rather than falling back to
// a direct in-process run.
// The outcome maps through the same terminal assembly #343 unified.
//
// The parent turn carries trace context (#364): a W3C traceparent is
// generated when the caller supplied none, sent as the traceparent
// request header on every A2A call, and echoed back in the terminal
// status' usage metadata — the parent's client call and the dispatch's
// server-side logs and usage share one trace ID. The decoded usage is
// returned alongside the result; the caller applies it to the parent
// session with one atomic UPDATE.
func (c *coordinator) runDispatchOverTransport(ctx context.Context, run dispatchRun) (dispatch.DispatchResult, *Usage) {
	host := c.a2aHost()
	if host == nil {
		slog.Error("Dispatch has no A2A host; failing the dispatch", "dispatch_id", run.entry.ID, "session_id", run.sessionID)
		return c.assembleTerminalDispatchResult(ctx, run, dispatchNaturalOutcomeFromTransport(DispatchTransportOutcome{
			Status: transportStatusFailed,
			Text:   "dispatch unavailable: no A2A host is wired",
		})), nil
	}
	entry, ok := run.reg.Get(run.entry.ID)
	if !ok || entry.Endpoint == "" || entry.AgentCard == nil {
		slog.Error("Dispatch is not served on the A2A host; failing the dispatch", "dispatch_id", run.entry.ID, "session_id", run.sessionID)
		return c.assembleTerminalDispatchResult(ctx, run, dispatchNaturalOutcomeFromTransport(DispatchTransportOutcome{
			Status: transportStatusFailed,
			Text:   "dispatch unavailable: no A2A endpoint on its registry entry",
		})), nil
	}
	if TraceparentFromContext(ctx) == "" {
		tp, err := NewTraceparent()
		if err != nil {
			slog.Warn("Failed to generate dispatch traceparent; call carries no trace context", "dispatch_id", run.entry.ID, "error", err)
		} else {
			ctx = WithTraceparent(ctx, tp)
		}
	}
	traceID := TraceIDFromTraceparent(TraceparentFromContext(ctx))
	slog.Debug("Dispatch A2A stream starting", "dispatch_id", run.entry.ID, "session_id", run.sessionID, "context_id", run.sessionID, "trace_id", traceID)
	outcome, err := host.StreamDispatch(ctx, DispatchTransportParams{
		Endpoint: entry.Endpoint,
		Card:     entry.AgentCard,
		Prompt:   run.prompt,
		// The context is the task session (#350): the served executor
		// resolves it to this dispatch's runner and session, and any
		// other context is rejected.
		ContextID: run.sessionID,
		// The served task outlives a dropped stream (#349): stamp the
		// task ID the moment the stream names it, so the run stays
		// recoverable and answerable through the registry.
		OnTask: func(taskID string) {
			c.recordDispatchTask(run, taskID)
			slog.Debug("Dispatch A2A task started", "dispatch_id", run.entry.ID, "session_id", run.sessionID, "context_id", run.sessionID, "task_id", taskID, "trace_id", traceID)
		},
		// A question the served agent parked on (#352) reaches the
		// parent's user, labeled with the dispatch's handle.
		OnInputRequired: func(ctx context.Context, req QuestionRequest) (QuestionAnswer, error) {
			return c.answerDispatchQuestion(ctx, run, entry.Handle, req)
		},
		// A permission request the served agent parked on (#353) goes
		// through the parent's approval flow, labeled with the handle.
		OnPermissionRequired: func(ctx context.Context, req PermissionPrompt) (bool, error) {
			return c.answerDispatchPermission(ctx, run, entry.Handle, req)
		},
	})
	if err != nil {
		slog.Error("Dispatch A2A stream failed", "dispatch_id", run.entry.ID, "session_id", run.sessionID, "context_id", run.sessionID, "trace_id", traceID, "error", err)
		// The served task runs on a detached context (#344): a stream
		// error before a terminal state leaves the agent running
		// unsupervised with its result headed for the trash. Cancel it
		// now, before the run's teardown closes the toolchain, and wait
		// — bounded — for the run to end so teardown never orphans a
		// live agent.
		c.cancelOrphanedDispatchRun(ctx, run)
		outcome = DispatchTransportOutcome{
			Status: transportStatusFailed,
			Text:   err.Error(),
		}
	}
	// Kill the run's background jobs before terminal assembly, so the
	// in-process salvage-diff fallback cannot race a job still writing
	// the workspace (#385).
	c.killDispatchSessionJobs(ctx, run)
	return c.assembleTerminalDispatchResult(ctx, run, dispatchNaturalOutcomeFromTransport(outcome)), outcome.Usage
}

// recordDispatchTask stamps the task ID a dispatch's stream named (#349)
// on its registry entry, so the run stays recoverable and answerable,
// and on its durable record (#355), so a restarted process can answer
// queries about the run through the same task.
func (c *coordinator) recordDispatchTask(run dispatchRun, taskID string) {
	run.reg.SetTaskID(run.entry.ID, taskID)
	c.liveDispatchMu.Lock()
	records := c.dispatchRecords
	c.liveDispatchMu.Unlock()
	if records != nil {
		if err := records.RecordTask(run.entry.ID, taskID); err != nil {
			slog.Warn("Failed to record dispatch task id", "dispatch_id", run.entry.ID, "error", err)
		}
	}
}

// cancelOrphanedDispatchRun cancels a dispatched agent whose transport
// stream failed before a terminal state (#344) and waits, bounded at
// ten seconds by polling IsSessionBusy, for the run to actually end:
// the served task runs on context.WithoutCancel, so without the
// explicit Cancel the agent keeps burning tokens after the stream is
// gone and nothing would ever reap it.
func (c *coordinator) cancelOrphanedDispatchRun(ctx context.Context, run dispatchRun) {
	if run.agent == nil {
		return
	}
	run.agent.Cancel(run.sessionID)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if !run.agent.HasPendingWork(run.sessionID) {
			return
		}
		if time.Now().After(deadline) {
			slog.Warn("Dispatched agent still busy after stream-error cancel", "dispatch_id", run.entry.ID, "session_id", run.sessionID)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// SetDispatchHost wires the A2A host (#70). Call once at app
// construction, before the first dispatch; nil disables dispatching —
// the tool refuses, and no dispatch ever runs unserved (#347).
func (c *coordinator) SetDispatchHost(host DispatchHost) {
	c.liveDispatchMu.Lock()
	defer c.liveDispatchMu.Unlock()
	c.dispatchHost = host
}

// dispatchHost returns the wired A2A host, if any.
func (c *coordinator) a2aHost() DispatchHost {
	c.liveDispatchMu.Lock()
	defer c.liveDispatchMu.Unlock()
	return c.dispatchHost
}

// startDispatchServer stands up the dispatch's A2A server (#70) and
// stamps its endpoint and card on the registry entry — the in-memory
// discovery surface. A start failure is a dispatch failure (#347): the
// caller tears the dispatch down and reports the tool error; nothing
// ever runs unserved. questions is the dispatched agent's own question
// service (#352), nil when it has no question tool; permissions is its
// scoped permission service (#353), whose requests the served executor
// parks the run on.
func (c *coordinator) startDispatchServer(ctx context.Context, provider *dispatch.GitWorktreeProvider, reg *dispatch.AgentRegistry, entryID, sessionID, handle, role string, runner SessionAgent, loaded []*skills.Skill, call SessionAgentCall, inactivityTimeout time.Duration, cancelReason func() string, usage func(ctx context.Context) (Usage, error), questions question.Service, permissions permission.Service) (stop func(), err error) {
	starter := c.a2aHost()
	if starter == nil {
		return nil, errors.New("no A2A host is wired")
	}

	// The dispatch is listed on the host's agent index (#421), scoped to
	// the session it was created from (#399).
	var parentSessionID string
	if entry, ok := reg.Get(entryID); ok {
		parentSessionID = entry.ParentSessionID
	}
	endpoint, card, stop, err := starter.StartDispatchServer(ctx, DispatchServerParams{
		DispatchID:      entryID,
		SessionID:       sessionID,
		Runner:          runner,
		Listed:          true,
		ParentSessionID: parentSessionID,
		Diff: func(ctx context.Context) (string, error) {
			entry, ok := reg.Get(entryID)
			if !ok {
				return "", fmt.Errorf("unknown dispatch %q", entryID)
			}
			return provider.Diff(ctx, entry)
		},
		Todos:             c.dispatchCollector,
		Name:              handle,
		Description:       role,
		Skills:            loaded,
		Call:              call,
		InactivityTimeout: inactivityTimeout,
		CancelReason:      cancelReason,
		Usage:             usage,
		Questions:         questions,
		Permissions:       permissions,
	})
	if err != nil {
		return nil, err
	}
	reg.SetEndpoint(entryID, endpoint, card)
	slog.Debug("Dispatch A2A server started", "dispatch_id", entryID, "endpoint", endpoint)
	return stop, nil
}

// resolvedSkills loads the skills a dispatch runs with from its scoped
// store: every discovered skill when nothing was requested, else exactly
// the requested ones. The card advertises what the agent actually has.
func resolvedSkills(store *config.ConfigStore, requested []string) []*skills.Skill {
	if store == nil {
		return nil
	}
	mgr := discoverSkills(store)
	all := mgr.AllSkills()
	if len(requested) == 0 {
		return all
	}
	var out []*skills.Skill
	for _, s := range all {
		if slices.Contains(requested, s.Name) {
			out = append(out, s)
		}
	}
	return out
}

// stopDispatchServer tears a dispatch's A2A server down and clears the
// registry entry's endpoint and card: a finished dispatch serves
// nothing, and discovery must not hand out a dead endpoint (#70's
// teardown half).
func (c *coordinator) stopDispatchServer(reg *dispatch.AgentRegistry, entryID string, stop func()) {
	if stop != nil {
		stop()
	}
	reg.SetEndpoint(entryID, "", nil)
}

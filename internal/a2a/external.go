package a2a

// External Agent Cards (#434): a runtime a2a agent definition names an
// Agent Card hosted elsewhere, and dispatches to it run through the
// same A2A client folding as a served dispatch. Everything about that
// remote is untrusted, so this file keeps three promises:
//
//   - The card is fetched without credentials, over https (plain http
//     only on loopback), with dial and total timeouts, never following a
//     redirect to another origin.
//   - Every later request is pinned to the card URL's origin: the HTTP
//     transport refuses any other origin outright, and the bearer token
//     is stamped by a call interceptor only for that origin. A card whose
//     service URL lives elsewhere is refused before anything carries the
//     token, so a tampered card cannot redirect it.
//   - The remote's output is data, not instructions: text is stripped of
//     control characters, capped, and scrubbed of the token; artifacts
//     are read as text and never as crush's diff; a request for input or
//     auth is refused by canceling the task, never forwarded.
//
// The host token (#357) never rides an external call: the external
// client has its own interceptor and credential, not the factory's.

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	a2aspec "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/dispatch"
)

const (
	// externalDialTimeout bounds each TCP dial to an external agent.
	externalDialTimeout = 10 * time.Second
	// externalTLSHandshakeTimeout bounds each TLS handshake.
	externalTLSHandshakeTimeout = 10 * time.Second
	// externalCardTimeout is the card fetch's total budget, redirects
	// and body included. Task calls have none: a stream lives as long as
	// the run, bounded by the idle timeout and kill.timeout instead.
	externalCardTimeout = 30 * time.Second
	// externalResponseHeaderTimeout bounds the wait for a streaming
	// call's response headers, as the served path's client does: a
	// streaming agent answers at once and talks on the stream. A
	// non-streaming card's blocking SendMessage answers only when the
	// task ends, so it is left to the idle timeout instead.
	externalResponseHeaderTimeout = 30 * time.Second
	// externalCancelTimeout bounds the best-effort tasks/cancel sent when
	// a stream ends without a terminal state.
	externalCancelTimeout = 10 * time.Second
	// maxExternalCardBytes caps the card body: a card is a small JSON
	// document, and a hostile endpoint must not stream gigabytes into it.
	maxExternalCardBytes = 1 << 20
	// maxExternalBodyBytes caps every task call's response body, a whole
	// event stream included: the parent keeps at most
	// maxExternalTextBytes of it, so a remote that keeps talking past
	// this is cut off rather than buffered.
	maxExternalBodyBytes = 16 << 20
	// maxExternalEventBytes caps one server-sent event: the SDK joins an
	// event's data lines without a bound, so a stream that sends this
	// much with no event boundary fails instead of growing one string.
	maxExternalEventBytes = 4 << 20
	// maxExternalArtifacts caps the distinct artifacts an external
	// agent's output is collected from; later ones are dropped.
	maxExternalArtifacts = 64
	// maxExternalTextBytes caps the text an external agent hands the
	// parent — findings and failure reasons alike — so a remote cannot
	// flood the parent's context.
	maxExternalTextBytes = 32 * 1024
	// maxExternalRedirects caps same-origin redirects.
	maxExternalRedirects = 5
)

// externalTruncatedMarker closes external text cut at the byte cap.
const externalTruncatedMarker = "\n... (external agent output truncated)"

// WithExternalTransport sets the base HTTP transport external agent
// calls dial through (#434), under the origin pin. It is the test seam
// that lets an httptest TLS server's certificate be trusted; production
// leaves it unset, and each resolved external agent gets a transport of
// its own with dial, TLS-handshake and proxy settings.
func WithExternalTransport(rt http.RoundTripper) ServerFactoryOption {
	return func(f *ServerFactory) { f.externalTransport = rt }
}

// externalBaseTransport returns the transport one external agent's
// requests go out on: the injected test transport, else a fresh one.
// Plain http is allowed only for a loopback card, so for an http origin
// the transport uses no proxy and dials only addresses the host resolves
// to on loopback: a name such as localhost is checked where it resolves,
// not where it reads.
func (f *ServerFactory) externalBaseTransport(pinned origin) http.RoundTripper {
	if f.externalTransport != nil && pinned.scheme != "http" {
		return f.externalTransport
	}
	dialer := &net.Dialer{
		Timeout:   externalDialTimeout,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: externalTLSHandshakeTimeout,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        4,
		IdleConnTimeout:     90 * time.Second,
	}
	if pinned.scheme == "http" {
		lookup := f.externalLookup
		if lookup == nil {
			lookup = net.DefaultResolver.LookupIPAddr
		}
		transport.Proxy = nil
		transport.DialContext = loopbackOnlyDial(dialer, lookup)
	}
	return transport
}

// errNotLoopback refuses a plain-http dial that would leave the machine.
var errNotLoopback = errors.New("a2a: refusing plain http to a host that is not a loopback address")

// withResponseHeaderTimeout returns base with its response-header
// timeout set, cloned so the card fetch's transport is left alone. A
// base that is not an *http.Transport is returned as is.
func withResponseHeaderTimeout(base http.RoundTripper, timeout time.Duration) http.RoundTripper {
	t, ok := base.(*http.Transport)
	if !ok {
		return base
	}
	clone := t.Clone()
	clone.ResponseHeaderTimeout = timeout
	return clone
}

// loopbackOnlyDial resolves the host itself and dials it only when every
// address it resolves to is loopback (#434), so plain http — allowed for
// a loopback card alone — never leaves the machine.
func loopbackOnlyDial(dialer *net.Dialer, lookup func(ctx context.Context, host string) ([]net.IPAddr, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := lookup(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%w: %s resolves to no address", errNotLoopback, host)
		}
		for _, ip := range ips {
			if !ip.IP.IsLoopback() {
				return nil, fmt.Errorf("%w: %s resolves to %s", errNotLoopback, host, ip.IP)
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
	}
}

// ResolveExternalAgent implements [agent.ExternalAgentResolver] (#434).
// It fetches the card without credentials and checks, in order: the
// card URL itself (https, or http on loopback, no userinfo), a JSON-RPC
// interface on the card URL's origin, and — when a token is set — an
// HTTP bearer security scheme. Only then is a client built that can
// carry the token, and that client only ever talks to the card's
// origin. No error it returns contains the token: none was sent yet.
func (f *ServerFactory) ResolveExternalAgent(ctx context.Context, p agent.ExternalAgentParams) (agent.ExternalAgent, error) {
	cardURL, err := config.ValidateAgentCardURL(p.CardURL)
	if err != nil {
		return nil, fmt.Errorf("a2a: agent card URL %w", err)
	}
	source := cardURL.String()
	pinned := originOf(cardURL)
	base := f.externalBaseTransport(pinned)

	card, err := fetchExternalCard(ctx, base, pinned, source)
	if err != nil {
		return nil, err
	}
	iface, err := selectExternalInterface(card, pinned, source)
	if err != nil {
		return nil, err
	}
	if !p.Token.IsZero() && !declaresBearerScheme(card) {
		return nil, fmt.Errorf("a2a: agent card %s declares no HTTP bearer security scheme; refusing to send the configured bearer token", source)
	}

	callBase := base
	if card.Capabilities.Streaming {
		callBase = withResponseHeaderTimeout(base, externalResponseHeaderTimeout)
	}
	httpClient := &http.Client{
		Transport: &pinnedTransport{
			base:          callBase,
			origin:        pinned,
			maxBody:       maxExternalBodyBytes,
			maxEventBytes: maxExternalEventBytes,
		},
		CheckRedirect: pinnedRedirects(pinned),
	}
	// The client sees only the pinned interface, so the SDK's transport
	// selection cannot wander to another URL the card listed.
	pinnedCard := *card
	pinnedCard.SupportedInterfaces = []*a2aspec.AgentInterface{iface}
	client, err := a2aclient.NewFromCard(
		ctx, &pinnedCard,
		a2aclient.WithJSONRPCTransport(httpClient),
		a2aclient.WithCallInterceptors(&externalAuthInterceptor{origin: pinned, token: p.Token}),
	)
	if err != nil {
		// The SDK's error lists the card's own protocol strings: keep them
		// out, the version rule is what the user needs.
		return nil, fmt.Errorf("a2a: agent card %s offers no JSON-RPC interface on a protocol version crush speaks (%s.x)", source, protocolMajor(a2aspec.Version))
	}
	return &externalAgent{
		client:   client,
		http:     httpClient,
		source:   source,
		endpoint: iface.URL,
		token:    p.Token,
	}, nil
}

// fetchExternalCard resolves the card with the SDK's resolver over an
// uncredentialed, origin-pinned client: a total timeout, a capped body,
// and no redirect off the card's origin. A failure is described without
// a word the remote controls (cardFetchFailure).
func fetchExternalCard(ctx context.Context, base http.RoundTripper, pinned origin, source string) (*a2aspec.AgentCard, error) {
	client := &http.Client{
		Transport:     &pinnedTransport{base: base, origin: pinned, maxBody: maxExternalCardBytes},
		CheckRedirect: pinnedRedirects(pinned),
		Timeout:       externalCardTimeout,
	}
	resolver := &agentcard.Resolver{
		Client: client,
		CardParser: func(body []byte) (*a2aspec.AgentCard, error) {
			card, err := agentcard.DefaultCardParser(body)
			if err != nil {
				// The parse error can quote the card: scheme names, keys.
				return nil, errInvalidCard
			}
			return card, nil
		},
	}
	card, err := resolver.Resolve(ctx, source)
	if err != nil {
		return nil, fmt.Errorf("a2a: resolve agent card %s: %s", source, cardFetchFailure(err))
	}
	return card, nil
}

// errInvalidCard stands in for a card body that does not parse.
var errInvalidCard = errors.New("the response is not a valid Agent Card")

// cardFetchFailure describes a failed card fetch without echoing
// anything the remote controls (#434): the HTTP status code but not its
// reason phrase, a size or redirect refusal but not the redirect target,
// and the kind of network failure but not a certificate's names. The
// card URL itself is the user's, and the caller names it.
func cardFetchFailure(err error) string {
	var status *agentcard.ErrStatusNotOK
	var tooLarge *http.MaxBytesError
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var netErr net.Error
	switch {
	case errors.As(err, &status):
		return fmt.Sprintf("HTTP status %d", status.StatusCode)
	case errors.As(err, &tooLarge):
		return fmt.Sprintf("the card is larger than %d bytes", maxExternalCardBytes)
	case errors.Is(err, errInvalidCard):
		return errInvalidCard.Error()
	case errors.Is(err, errCrossOriginRedirect), errors.Is(err, errTooManyRedirects), errors.Is(err, errNotLoopback):
		return unwrapSentinel(err)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timed out"
	case errors.As(err, &dnsErr):
		return "the host name did not resolve"
	case errors.As(err, &certErr):
		return "TLS certificate verification failed"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	default:
		return "the request failed"
	}
}

// unwrapSentinel returns the message of the first of the redirect and
// loopback sentinels err wraps — fixed text, nothing from the remote.
func unwrapSentinel(err error) string {
	for _, sentinel := range []error{errCrossOriginRedirect, errTooManyRedirects, errNotLoopback} {
		if errors.Is(err, sentinel) {
			return sentinel.Error()
		}
	}
	return "the request failed"
}

// knownBindings are the protocol bindings an error may name; any other
// binding a card lists is counted, never quoted.
var knownBindings = map[string]bool{
	string(a2aspec.TransportProtocolJSONRPC):  true,
	string(a2aspec.TransportProtocolGRPC):     true,
	string(a2aspec.TransportProtocolHTTPJSON): true,
}

// selectExternalInterface picks a JSON-RPC interface on the card URL's
// origin, preferring the first whose protocol version is 1.x — the major
// version crush speaks — over an earlier one on another version. A card
// whose JSON-RPC service lives only on another origin is refused: the
// request, and its credential, go where the user pointed, or nowhere.
func selectExternalInterface(card *a2aspec.AgentCard, pinned origin, source string) (*a2aspec.AgentInterface, error) {
	var offered []string
	var candidates []*a2aspec.AgentInterface
	unknown := 0
	foreign := false
	for _, iface := range card.SupportedInterfaces {
		if iface == nil {
			continue
		}
		if name := strings.ToUpper(string(iface.ProtocolBinding)); knownBindings[name] {
			offered = append(offered, name)
		} else {
			unknown++
		}
		if !strings.EqualFold(string(iface.ProtocolBinding), string(a2aspec.TransportProtocolJSONRPC)) {
			continue
		}
		u, err := url.Parse(iface.URL)
		if err != nil || !u.IsAbs() || u.Hostname() == "" {
			continue
		}
		if originOf(u) != pinned {
			foreign = true
			continue
		}
		selected := *iface
		selected.ProtocolBinding = a2aspec.TransportProtocolJSONRPC
		candidates = append(candidates, &selected)
	}
	for _, iface := range candidates {
		if protocolMajor(iface.ProtocolVersion) == protocolMajor(a2aspec.Version) {
			return iface, nil
		}
	}
	if len(candidates) > 0 {
		return candidates[0], nil
	}
	if foreign {
		return nil, fmt.Errorf("a2a: agent card %s names its JSON-RPC service on another origin than %s; refusing it so a tampered card cannot redirect requests or credentials", source, pinned)
	}
	if unknown > 0 {
		offered = append(offered, fmt.Sprintf("%d unrecognized", unknown))
	}
	return nil, fmt.Errorf("a2a: agent card %s offers no supported transport: want %s on %s, card offers %d interfaces [%s]",
		source, a2aspec.TransportProtocolJSONRPC, pinned, len(card.SupportedInterfaces), strings.Join(offered, ", "))
}

// protocolMajor returns a protocol version's major component: "1" for
// "1.0", "v1.2" or "1".
func protocolMajor(version a2aspec.ProtocolVersion) string {
	major, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(string(version)), "v"), ".")
	return major
}

// declaresBearerScheme reports whether the card declares an HTTP bearer
// security scheme, the only scheme a definition's auth can satisfy.
func declaresBearerScheme(card *a2aspec.AgentCard) bool {
	for _, scheme := range card.SecuritySchemes {
		if s, ok := scheme.(a2aspec.HTTPAuthSecurityScheme); ok && strings.EqualFold(s.Scheme, "bearer") {
			return true
		}
	}
	return false
}

// origin is a URL's scheme, host, and port, normalized: the unit every
// external request is pinned to.
type origin struct {
	scheme string
	host   string
}

// originOf returns u's origin, lowercased, with the scheme's default
// port filled in so https://h and https://h:443 compare equal.
func originOf(u *url.URL) origin {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return origin{scheme: scheme, host: net.JoinHostPort(strings.ToLower(u.Hostname()), port)}
}

func (o origin) String() string { return o.scheme + "://" + o.host }

// pinnedTransport is the round tripper under every external request
// (#434): a request to any origin but the pinned one is refused before
// it is sent, whatever produced it — a tampered card, a redirect, or a
// future SDK path. maxBody, when positive, caps response bodies, and
// maxEventBytes, when positive, caps each server-sent event in a
// text/event-stream body.
type pinnedTransport struct {
	base          http.RoundTripper
	origin        origin
	maxBody       int64
	maxEventBytes int64
}

func (t *pinnedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if originOf(req.URL) != t.origin {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("a2a: refusing a request off this external agent's pinned origin %s", t.origin)
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	if t.maxBody > 0 {
		resp.Body = http.MaxBytesReader(nil, resp.Body, t.maxBody)
	}
	if t.maxEventBytes > 0 && strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		resp.Body = &sseEventLimit{body: resp.Body, limit: t.maxEventBytes, lineEmpty: true}
	}
	return resp, nil
}

// errSSEEventTooLarge ends an event stream that sent too much without an
// event boundary.
var errSSEEventTooLarge = fmt.Errorf("a2a: external agent sent a server-sent event over %d bytes", maxExternalEventBytes)

// sseEventLimit wraps an event-stream body and fails the read once more
// than limit bytes arrive without an event boundary — a blank line, in
// any of the LF, CRLF and CR line endings the format allows.
type sseEventLimit struct {
	body  io.ReadCloser
	limit int64
	// since counts the bytes read since the last event boundary.
	since int64
	// lineEmpty reports that the current line has no characters yet;
	// a line ending that finds it set is a boundary.
	lineEmpty bool
	// afterCR reports that the previous byte was a CR, so an LF right
	// after it belongs to the same line ending.
	afterCR bool
}

func (s *sseEventLimit) Read(p []byte) (int, error) {
	n, err := s.body.Read(p)
	for _, b := range p[:n] {
		switch {
		case b == '\n' && s.afterCR:
			s.afterCR = false
			continue
		case b == '\n' || b == '\r':
			s.afterCR = b == '\r'
			if s.lineEmpty {
				s.since = 0
				continue
			}
			s.lineEmpty = true
		default:
			s.afterCR = false
			s.lineEmpty = false
		}
		s.since++
		if s.since > s.limit {
			return 0, errSSEEventTooLarge
		}
	}
	return n, err
}

func (s *sseEventLimit) Close() error { return s.body.Close() }

// CloseIdleConnections forwards to the base transport, so closing the
// client releases its pooled connections.
func (t *pinnedTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// Redirect refusals, worded without the remote's redirect target.
var (
	errCrossOriginRedirect = errors.New("refusing a cross-origin redirect")
	errTooManyRedirects    = fmt.Errorf("stopped after %d redirects", maxExternalRedirects)
)

// pinnedRedirects is the redirect policy for external requests: follow
// a few redirects within the pinned origin, never one off it.
func pinnedRedirects(pinned origin) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxExternalRedirects {
			return errTooManyRedirects
		}
		if originOf(req.URL) != pinned {
			return errCrossOriginRedirect
		}
		return nil
	}
}

// externalAuthInterceptor stamps the external agent's bearer credential
// on every call (#434) — the client interceptor seam #357 introduced,
// with a credential of its own: the host token never rides an external
// call. A call whose base URL is off the pinned origin is refused before
// it is sent, token or not.
type externalAuthInterceptor struct {
	a2aclient.PassthroughInterceptor
	origin origin
	token  agent.Secret
}

// Before implements [a2aclient.CallInterceptor].
func (i *externalAuthInterceptor) Before(ctx context.Context, req *a2aclient.Request) (context.Context, any, error) {
	u, err := url.Parse(req.BaseURL)
	if err != nil || originOf(u) != i.origin {
		return ctx, nil, fmt.Errorf("a2a: refusing a call off the external agent's origin %s", i.origin)
	}
	if i.token.IsZero() {
		return ctx, nil, nil
	}
	if req.ServiceParams == nil {
		req.ServiceParams = a2aclient.ServiceParams{}
	}
	// Replace, never append: one credential, whatever the context held.
	delete(req.ServiceParams, bearerAuthorizationHeader)
	req.ServiceParams[strings.ToLower(bearerAuthorizationHeader)] = []string{"Bearer " + i.token.Reveal()}
	return ctx, nil, nil
}

// externalAgent implements [agent.ExternalAgent]: one resolved card and
// the pinned, credentialed client that drives it.
type externalAgent struct {
	client   *a2aclient.Client
	http     *http.Client
	source   string
	endpoint string
	token    agent.Secret
}

var _ agent.ExternalAgent = (*externalAgent)(nil)

// Compile-time proof the factory resolves external agents.
var _ agent.ExternalAgentResolver = (*ServerFactory)(nil)

func (a *externalAgent) Source() string   { return a.source }
func (a *externalAgent) Endpoint() string { return a.endpoint }

// Close releases the client's pooled connections.
func (a *externalAgent) Close() { a.http.CloseIdleConnections() }

// Stream implements [agent.ExternalAgent]. It sends the prompt as a new
// task — with no context ID, so the remote assigns its own and crush's
// session IDs stay local, and with no extensions activated — and folds
// the stream with the served dispatch's machinery: task-ID tracking and
// resubscribe on a dropped stream (#349). It ends on the first of:
//
//   - a terminal state, or a bare message reply: the natural outcome,
//     which wins over a kill that raced it;
//   - a kill or the idle timeout: the stream is cut, the task canceled
//     with the reason (#348), and the outcome is canceled with it;
//   - input-required or auth-required: refused, never forwarded — the
//     task is canceled and the outcome fails with the reason.
//
// Every text and error that leaves here is sanitized, capped, and
// scrubbed of the token.
func (a *externalAgent) Stream(ctx context.Context, p agent.ExternalDispatchParams) (agent.DispatchTransportOutcome, error) {
	if p.Prompt == "" {
		return agent.DispatchTransportOutcome{}, errors.New("a2a: dispatch prompt is empty")
	}
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	watch := startStreamWatch(p.IdleTimeout, p.Kill, cancelStream)
	defer watch.stop()

	s := &dispatchStream{
		params:   agent.DispatchTransportParams{OnTask: p.OnTask},
		client:   a.client,
		external: &externalFold{token: a.token},
		onEvent:  watch.touch,
	}
	req := &a2aspec.SendMessageRequest{
		Message: a2aspec.NewMessage(a2aspec.MessageRoleUser, a2aspec.NewTextPart(p.Prompt)),
	}
	err := s.consume(streamCtx, a.client.SendStreamingMessage(streamCtx, req))
	watch.stop()

	switch reason := watch.reason(); {
	case s.outcome.Status != "":
		return a.finish(s), nil
	case reason != "":
		a.cancelRemote(ctx, s.taskID, reason)
		return agent.DispatchTransportOutcome{
			Status:        DispatchStatusCanceled,
			Text:          reason,
			WorkingEvents: s.outcome.WorkingEvents,
		}, nil
	case s.question != nil:
		refusal := pauseRefusal(s.external.pausedOn)
		a.cancelRemote(ctx, s.taskID, refusal)
		return agent.DispatchTransportOutcome{
			Status:        DispatchStatusFailed,
			Text:          refusal,
			WorkingEvents: s.outcome.WorkingEvents,
		}, nil
	case errors.Is(err, errInvalidTaskID):
		// Refused before the ID was recorded: nothing to cancel by it,
		// and the error is crush's own words.
		return agent.DispatchTransportOutcome{}, err
	case err != nil:
		// The stream is gone and resume could not bring it back: the
		// remote task would run on unsupervised, its result unread.
		a.cancelRemote(ctx, s.taskID, "crush lost the stream")
		// The error can carry the remote's own words (a JSON-RPC error
		// message): labeled, sanitized, and scrubbed.
		return agent.DispatchTransportOutcome{}, fmt.Errorf("a2a: external agent stream failed: %s", untrustedLabeled(err.Error(), a.token))
	default:
		a.cancelRemote(ctx, s.taskID, "the stream ended without a terminal state")
		return agent.DispatchTransportOutcome{}, errors.New("a2a: external agent stream ended without a terminal state")
	}
}

// pauseRefusal is the failure reason for an external task that paused
// for input or auth: crush never forwards an external agent's requests
// to the user's question or permission handlers.
func pauseRefusal(state a2aspec.TaskState) string {
	what := "input"
	if state == a2aspec.TaskStateAuthRequired {
		what = "authentication"
	}
	return fmt.Sprintf("the external agent asked for %s; crush does not forward an external agent's input, permission, or auth requests, so its task was canceled. Re-dispatch with a self-contained prompt", what)
}

// finish assembles the natural outcome: the terminal status text, then
// any artifact text, as one untrusted, capped, token-free text. Nothing
// else the remote sent survives: no diff, usage, or todo progress.
func (a *externalAgent) finish(s *dispatchStream) agent.DispatchTransportOutcome {
	text := s.outcome.Text
	if artifacts := s.external.text(); artifacts != "" {
		if text != "" {
			text += "\n\n"
		}
		text += artifacts
	}
	return agent.DispatchTransportOutcome{
		Status:        s.outcome.Status,
		Text:          untrustedLabeled(text, a.token),
		WorkingEvents: s.outcome.WorkingEvents,
	}
}

// untrustedLabeled is untrustedText with dispatch.UntrustedPrefix in
// front, for remote text that lands where it could pass for crush's
// own; empty text stays empty.
func untrustedLabeled(s string, token agent.Secret) string {
	s = untrustedText(s, token)
	if s == "" {
		return ""
	}
	return dispatch.UntrustedPrefix + s
}

// cancelRemote sends a best-effort tasks/cancel carrying reason (#348)
// for a task the stream no longer follows. It runs on a bounded context
// detached from the caller's, so a kill that ended the caller's context
// still reaches the remote.
func (a *externalAgent) cancelRemote(ctx context.Context, taskID a2aspec.TaskID, reason string) {
	if taskID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), externalCancelTimeout)
	defer cancel()
	_, err := cancelTask(ctx, a.client, &a2aspec.CancelTaskRequest{
		ID: taskID,
		Metadata: map[string]any{
			CancelReasonMetadataKey: CancelReason{Reason: reason},
		},
	})
	if err != nil {
		slog.Warn("External agent task cancel failed", "source", a.source, "task_id", taskID, "error", untrustedLabeled(err.Error(), a.token))
	}
}

// externalFold collects an external agent's artifacts as text (#434):
// each artifact by ID in arrival order, appended or replaced as its
// updates say, under one byte budget. Nothing in it is ever read as a
// diff or written anywhere.
type externalFold struct {
	// token is scrubbed from every artifact's text before the budget cut,
	// so the cut cannot leave a prefix of it behind.
	token agent.Secret
	order []a2aspec.ArtifactID
	texts map[a2aspec.ArtifactID]string
	size  int
	// pausedOn is the state the task parked on — input-required or
	// auth-required — set when the stream pauses.
	pausedOn a2aspec.TaskState
}

// artifactUpdate folds one artifact update event.
func (f *externalFold) artifactUpdate(ev *a2aspec.TaskArtifactUpdateEvent) {
	if ev == nil {
		return
	}
	f.artifact(ev.Artifact, ev.Append)
}

// artifact folds one artifact's text parts, appending to the artifact's
// text so far when appendTo is set.
func (f *externalFold) artifact(art *a2aspec.Artifact, appendTo bool) {
	if art == nil {
		return
	}
	if f.texts == nil {
		f.texts = make(map[a2aspec.ArtifactID]string)
	}
	var b strings.Builder
	for _, part := range art.Parts {
		if part == nil {
			continue
		}
		if t := part.Text(); t != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(t)
		}
	}
	current, seen := f.texts[art.ID]
	if !seen {
		if len(f.order) >= maxExternalArtifacts {
			return
		}
		f.order = append(f.order, art.ID)
	}
	text := sanitizeRemote(b.String())
	if appendTo {
		text = current + text
	}
	// Scrub before the budget cut, then cut: the budget is shared, past
	// it text is cut rather than buffered, and the final cap marks the
	// truncation.
	text = redactToken(text, f.token)
	if room := maxExternalTextBytes + 1 - (f.size - len(current)); len(text) > room {
		text = cutText(text, max(room, 0), f.token)
	}
	f.size += len(text) - len(current)
	f.texts[art.ID] = text
}

// snapshot folds a task snapshot: its artifacts replace everything
// collected so far — the snapshot is the server's accumulated state —
// and a terminal state lands when none has.
func (f *externalFold) snapshot(outcome *agent.DispatchTransportOutcome, task *a2aspec.Task) {
	if task == nil {
		return
	}
	f.order, f.texts, f.size = nil, nil, 0
	for _, art := range task.Artifacts {
		f.artifact(art, false)
	}
	if isTerminalTaskState(task.Status.State) && outcome.Status == "" {
		applyTaskSnapshot(outcome, task)
	}
}

// reply folds a bare message reply: the exchange is over, and the
// message is the result.
func (f *externalFold) reply(outcome *agent.DispatchTransportOutcome, msg *a2aspec.Message) {
	if outcome.Status != "" {
		return
	}
	outcome.Status = DispatchStatusCompleted
	outcome.Text = statusUpdateMessageText(&a2aspec.TaskStatusUpdateEvent{Status: a2aspec.TaskStatus{Message: msg}})
}

// text returns the collected artifact text, artifacts separated by a
// blank line.
func (f *externalFold) text() string {
	parts := make([]string, 0, len(f.order))
	for _, id := range f.order {
		if t := f.texts[id]; t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n")
}

// untrustedText prepares remote-controlled text for the parent:
// sanitizeRemote drops what a reader cannot see, the token is scrubbed in
// case the remote echoed it back — after sanitizing, so a token split by
// an invisible character is still caught, and before the cap, so a token
// the cap would cut is still whole — and the result is capped, with a
// token prefix the cut left dangling scrubbed too. The scrub is exact:
// an encoded or partial echo the remote sends on purpose is not caught.
func untrustedText(s string, token agent.Secret) string {
	s = redactToken(sanitizeRemote(s), token)
	if len(s) > maxExternalTextBytes {
		s = cutText(s, maxExternalTextBytes, token) + externalTruncatedMarker
	}
	return s
}

// sanitizeRemote makes remote text valid UTF-8 and drops what a reader
// cannot see but a model or terminal still acts on: control characters
// other than newline and tab (terminal escapes, carriage returns), and
// format characters — bidirectional overrides, zero-width spaces and
// joiners, word joiners, byte-order marks, and the tag block — except
// the zero-width joiner that emoji sequences need.
func sanitizeRemote(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t' || r == zeroWidthJoiner:
			return r
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Bidi_Control, r):
			return -1
		case r >= 0xE0000 && r <= 0xE007F:
			// The tag block: invisible, and able to spell text.
			return -1
		}
		return r
	}, s)
}

// zeroWidthJoiner is the one format character sanitizeRemote keeps.
const zeroWidthJoiner = '\u200D'

// redactedToken replaces a scrubbed credential.
const redactedToken = "[REDACTED]"

// minDanglingToken is the shortest token prefix cutText scrubs at a cut:
// fewer bytes than this say nothing about the credential.
const minDanglingToken = 4

// redactToken replaces every whole occurrence of the token in s.
func redactToken(s string, token agent.Secret) string {
	if token.IsZero() {
		return s
	}
	return strings.ReplaceAll(s, token.Reveal(), redactedToken)
}

// cutText cuts s to at most n bytes without splitting a rune, then
// scrubs a token prefix the cut left dangling at the end: whole tokens
// are redacted before any cut, so a dangling prefix is the only part of
// one a cut can expose.
func cutText(s string, n int, token agent.Secret) string {
	if len(s) <= n {
		return s
	}
	s = truncateUTF8(s, n)
	if token.IsZero() {
		return s
	}
	t := token.Reveal()
	for k := min(len(t)-1, len(s)); k >= minDanglingToken; k-- {
		if strings.HasSuffix(s, t[:k]) {
			return s[:len(s)-k] + redactedToken
		}
	}
	return s
}

// truncateUTF8 cuts s to at most n bytes without splitting a rune.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// streamWatch ends an external stream (#434) when it stays silent for
// the idle timeout or when its run is killed, recording why. The idle
// timeout trips the run's kill switch with dispatch.ReasonIdleTimeout,
// so the coordinator reads every kill from one witness; a kill that is
// already recorded wins.
type streamWatch struct {
	touched chan struct{}
	quit    chan struct{}
	done    chan struct{}
	once    sync.Once

	mu    sync.Mutex
	cause string
}

// startStreamWatch arms the watch: cancel cuts the stream. A zero idle
// timeout and a nil kill switch leave nothing to watch for.
func startStreamWatch(idle time.Duration, kill agent.RunKill, cancel context.CancelFunc) *streamWatch {
	w := &streamWatch{
		touched: make(chan struct{}, 1),
		quit:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	var killed <-chan struct{}
	if kill != nil {
		killed = kill.Killed()
	}
	go func() {
		defer close(w.done)
		var idleC <-chan time.Time
		var timer *time.Timer
		if idle > 0 {
			timer = time.NewTimer(idle)
			defer timer.Stop()
			idleC = timer.C
		}
		for {
			select {
			case <-w.quit:
				return
			case <-w.touched:
				if timer != nil {
					timer.Reset(idle)
				}
			case <-idleC:
				reason := dispatch.ReasonIdleTimeout
				if kill != nil {
					kill.Kill(reason)
					reason = kill.Reason()
				}
				w.end(reason, cancel)
				return
			case <-killed:
				w.end(kill.Reason(), cancel)
				return
			}
		}
	}()
	return w
}

// touch records stream activity; it never blocks.
func (w *streamWatch) touch() {
	select {
	case w.touched <- struct{}{}:
	default:
	}
}

// end records the reason and cuts the stream.
func (w *streamWatch) end(reason string, cancel context.CancelFunc) {
	w.mu.Lock()
	w.cause = reason
	w.mu.Unlock()
	cancel()
}

// stop ends the watch and waits for it. Safe to call more than once.
func (w *streamWatch) stop() {
	w.once.Do(func() { close(w.quit) })
	<-w.done
}

// reason returns why the watch cut the stream, empty when it did not.
func (w *streamWatch) reason() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cause
}

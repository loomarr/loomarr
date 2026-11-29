// Package httpcore is the plumbing every API area shares and none owns: RFC 7807 problem
// constructors and the transformer that stamps them with the request id, the request-id and
// security-header middleware, the caller's role and the authorizer seam, the route-role marker
// every registration carries, the raw-operation helpers, the wire-JSON never-null format and the
// docs page. It knows no Server, no store and no domain package, so the per-area handler packages
// under internal/api and the router in internal/api both build on it.
package httpcore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"sync"

	"github.com/danielgtaylor/huma/v2"
)

func StatusFromError(err error, fallback int) int {
	var statusErr huma.StatusError
	if errors.As(err, &statusErr) {
		return statusErr.GetStatus()
	}
	return fallback
}

// Loomarr's error copy convention (§7). Every problem a person can see is written for a
// person: a short Title-Case `title` and a full-sentence `detail` that says how to fix it —
// never a lowercase fragment, never a raw API path or stack. RFC 7807's other two fields
// carry the machine detail instead: `instance` is the request correlation id (so a
// developer greps the logs), and `type` optionally links to the troubleshooting docs.
//
// Use Problem / the status shims below at every call site so title+detail are always set
// together. The bare huma.Error4xx helpers default the title to the HTTP status label
// ("Unauthorized") and take only a detail, which reads as "Unauthorized / invalid username
// or password".

// Problem builds a problem with an explicit friendly title and detail. docHref is an optional
// anchor into the embedded troubleshooting docs (e.g. "troubleshooting#llm"); it becomes the
// problem's `type`. The request `instance` id + server-side logging are added centrally by
// ErrorTransformer, so callers never handle them.
func Problem(status int, title, detail string, docHref ...string) huma.StatusError {
	m := &ProblemDetail{ErrorModel: huma.ErrorModel{Status: status, Title: title, Detail: detail}}
	if len(docHref) > 0 && docHref[0] != "" {
		m.Type = "/help?page=" + docHref[0]
	}
	return m
}

// ProblemCode names a refusal a client treats differently from others of the same status. A title
// is copy, so a client never branches on it.
type ProblemCode string

// ProblemChannelChanged is a channel save made from a stale revision: refetch and retry.
const ProblemChannelChanged ProblemCode = "channel_changed"

// problemCodes lists every ProblemCode constant.
var problemCodes = []ProblemCode{ProblemChannelChanged}

// ProblemDetail is the problem body every refusal carries: RFC 7807 plus an optional code. The
// spec names its schema ErrorModel (see SchemaName). A new code is added to problemCodes and to
// the enum tag too.
type ProblemDetail struct {
	huma.ErrorModel
	Code ProblemCode `json:"code,omitempty" enum:"channel_changed" doc:"Machine-readable reason, set only where a client handles this refusal differently"`
}

// CodedConflict is a 409 a client can recognise by its code.
func CodedConflict(code ProblemCode, title, detail string) huma.StatusError {
	return &ProblemDetail{
		ErrorModel: huma.ErrorModel{Status: http.StatusConflict, Title: title, Detail: detail},
		Code:       code,
	}
}

// SchemaName is huma's namer, with ProblemDetail published as ErrorModel.
func SchemaName(t reflect.Type, hint string) string {
	base := t
	for base.Kind() == reflect.Pointer {
		base = base.Elem()
	}
	if base == reflect.TypeFor[ProblemDetail]() {
		return "ErrorModel"
	}
	return huma.DefaultSchemaNamer(t, hint)
}

// installOnce keeps the write to huma.NewError single: API configs are built in parallel, and a
// second install would wrap the first.
var installOnce sync.Once

// InstallProblemErrors makes huma build its own refusals (validation, huma.WriteErr) and derive the
// spec's error schema as ProblemDetail, through huma's customisation point, the process-wide
// huma.NewError. Call it before registering operations: until then those are a bare ErrorModel, and
// ProblemWithCause drops its causes.
func InstallProblemErrors() {
	installOnce.Do(func() {
		build := huma.NewError
		huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
			built := build(status, msg, errs...)
			m, ok := built.(*huma.ErrorModel)
			if !ok {
				return built
			}
			return &ProblemDetail{ErrorModel: *m}
		}
	})
}

// ProblemWithCause is Problem for a call that has an underlying cause to record. The cause is
// passed to huma so ErrorTransformer logs it (keyed by the request id) — it is
// NOT shown to the client. Use this wherever a failure has an `err` to keep.
func ProblemWithCause(status int, title, detail string, errs ...error) huma.StatusError {
	// Build via huma so the causes ride along as ErrorModel.Errors for the hook to log;
	// then overwrite the status-label title with our friendly one.
	m, ok := huma.NewError(status, detail, errs...).(*ProblemDetail)
	if !ok {
		return Problem(status, title, detail)
	}
	m.Title = title
	return m
}

// Status shims — the same set the handlers reach for, but title-first so the friendly
// summary is impossible to forget. detail should be a full sentence.
//
// There is deliberately no 403 shim: the authorization middleware writes every 403 through
// huma.WriteErr so the request-id stamping applies.
func BadRequest(title, detail string, doc ...string) huma.StatusError {
	return Problem(http.StatusBadRequest, title, detail, doc...)
}
func Unauthorized(title, detail string, doc ...string) huma.StatusError {
	return Problem(http.StatusUnauthorized, title, detail, doc...)
}
func NotFound(title, detail string, doc ...string) huma.StatusError {
	return Problem(http.StatusNotFound, title, detail, doc...)
}
func Gone(title, detail string, doc ...string) huma.StatusError {
	return Problem(http.StatusGone, title, detail, doc...)
}
func Conflict(title, detail string, doc ...string) huma.StatusError {
	return Problem(http.StatusConflict, title, detail, doc...)
}
func FeatureNotConfigured(title, detail string) huma.StatusError {
	return &ProblemDetail{ErrorModel: huma.ErrorModel{
		Status: http.StatusConflict,
		Title:  title,
		Detail: detail,
		Type:   "feature_not_configured",
	}}
}
func GroundingNotConfigured(title, detail string) huma.StatusError {
	return &ProblemDetail{ErrorModel: huma.ErrorModel{
		Status: http.StatusConflict,
		Title:  title,
		Detail: detail,
		Type:   "grounding_not_configured",
	}}
}
func Unprocessable(title, detail string, doc ...string) huma.StatusError {
	return Problem(http.StatusUnprocessableEntity, title, detail, doc...)
}

// PasswordTooShort is the one refusal every password-setting route returns for a password below
// minLen characters. Each such route also declares minLength on its body field, so the spec carries
// the bound to clients.
func PasswordTooShort(minLen int) huma.StatusError {
	return Unprocessable("Password too short", fmt.Sprintf("Use at least %d characters.", minLen))
}

func TooManyRequests(title, detail string, doc ...string) huma.StatusError {
	return Problem(http.StatusTooManyRequests, title, detail, doc...)
}
func ServiceUnavailable(title, detail string, doc ...string) huma.StatusError {
	return Problem(http.StatusServiceUnavailable, title, detail, doc...)
}
func NotImplemented(title, detail string, doc ...string) huma.StatusError {
	return Problem(http.StatusNotImplemented, title, detail, doc...)
}

// Note: 5xx sites (BadGateway/Internal) always carry a cause, so they go through
// ProblemWithCause rather than a plain shim — no cause-less 5xx shim is needed.

// ErrorTransformer is the response transformer registered once in the huma config, so that
// EVERY problem — ours via Problem, huma's own validation errors, and anything from
// huma.WriteErr — is stamped with the request's correlation id (RFC 7807 `instance`) and
// logged with its full detail keyed by that id. This is the seam that lets us strip
// debugging text from client-facing copy without losing debuggability: the id on the
// response points a developer straight at the server log line.
//
// A returned StatusError is written directly by huma (bypassing NewErrorWithContext), but it
// STILL flows through the response Transformer — with the request context — so a transformer
// is the one seam that catches every error body. Registered once in humaConfig.
func ErrorTransformer(log *slog.Logger) huma.Transformer {
	return func(ctx huma.Context, _ string, v any) (any, error) {
		var m *huma.ErrorModel
		switch body := v.(type) {
		case *ProblemDetail:
			m = &body.ErrorModel
		case *huma.ErrorModel:
			m = body
		default:
			return v, nil // not an error body — leave it alone
		}
		reqID, path := "", ""
		if ctx != nil {
			reqID = RequestIDFrom(ctx.Context())
			if op := ctx.Operation(); op != nil {
				path = op.Method + " " + op.Path
			}
		}
		if reqID != "" {
			m.Instance = reqID
		}
		// Log server-side detail keyed by the id. 5xx are our errors; 4xx are the client's
		// mistake (info). m.Errors carries the wrapped causes we deliberately kept OUT of the
		// client-facing detail — this is where a developer reads them.
		eventName := "api.request_rejected"
		if m.Status >= 500 {
			eventName = "api.request_failed"
		}
		attrs := []any{
			"event", eventName, "subsystem", "api", "request_id", reqID, "instance", reqID,
			"status", m.Status, "path", path, "title", m.Title, "detail", m.Detail,
		}
		if len(m.Errors) > 0 {
			attrs = append(attrs, "cause", joinErrorDetails(m.Errors))
		}
		if m.Status >= 500 && ctx != nil && errors.Is(ctx.Context().Err(), context.Canceled) {
			// The client hung up mid-request; the handler's "context canceled" surfaced as a 500
			// but nobody is left to receive it and it is not our fault. Kept at debug for tracing.
			log.Debug("request cancelled by client", "event", "api.request_cancelled",
				"subsystem", "api", "request_id", reqID, "path", path)
		} else if m.Status >= 500 {
			log.Error("request failed", attrs...)
		} else if m.Status >= 400 {
			log.Info("request rejected", attrs...)
		}
		return v, nil
	}
}

// WriteJSON writes v as the response body through the wire-JSON format, so a nil slice or map is
// `[]` or `{}` on the wire, never null.
func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = WireJSONFormat.Marshal(w, v)
}

// WriteProblem sends an RFC 7807 problem+json body from a PLAIN mux handler (the ones Huma
// doesn't wrap: the SPA catch-all's /v1 404, and a RawOp handler refusing mid-body). It mirrors what the Huma
// path produces — friendly title+detail plus the request `instance` id — so a client sees
// the same shape everywhere. Logs 4xx/5xx server-side keyed by the id, like the Huma hook; a nil
// log writes the body and logs nothing.
func WriteProblem(log *slog.Logger, w http.ResponseWriter, r *http.Request, status int, title, detail string) {
	reqID := RequestIDFrom(r.Context())
	body := &ProblemDetail{ErrorModel: huma.ErrorModel{Status: status, Title: title, Detail: detail, Instance: reqID}}
	if log != nil {
		eventName := "api.request_rejected"
		if status >= 500 {
			eventName = "api.request_failed"
		}
		attrs := []any{
			"event", eventName, "subsystem", "api", "request_id", reqID, "instance", reqID,
			"status", status, "path", r.Method + " " + r.URL.Path, "detail", detail,
		}
		if status >= 500 {
			log.Error("request failed", attrs...)
		} else if status >= 400 {
			log.Info("request rejected", attrs...)
		}
	}
	WriteJSON(w, status, body)
}

func joinErrorDetails(errs []*huma.ErrorDetail) string {
	out := ""
	for i, e := range errs {
		if e == nil {
			continue
		}
		if i > 0 {
			out += "; "
		}
		out += e.Message
	}
	return out
}

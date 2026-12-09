---
title: Logging with slog (dev-next)
sidebar_label: Logging with slog
description: The next-gen SDK's logging, log/slog, the front-end/back-end split, context correlation, levels, redaction, and testing.
---

# Logging with slog

**Status: In development** on dx-common-go's `dev-next` branch ([what is dev-next?](index.md)). Services on `dev` still
log with zap as taught in [Structured logging](../module-2-intermediate/05-logging.md); this lesson is how they will log
once they move to `dev-next`, and how dx-user-go's `dev-next` already does.

On `dev-next`, DX services log with the standard library's `log/slog`. This lesson explains why it is built in two halves, how a
line picks up its request id without you passing one, what to log at which level, and how to test it.

## Log events, not prose

~~~go
s.log.InfoContext(ctx, "widget created",
    slog.String("widget_id", widget.ID),
    slog.String("org_id", widget.OrgID),
)
~~~

The message is a constant that names the event; the variable parts are **attributes** (key/value pairs with a type).
A constant message is what makes a log searchable: `msg="widget created"` finds every widget creation. Stable,
`snake_case` keys make the attributes filterable.

Notice what is missing: no `request_id`. That comes from `ctx`, as the next sections show.

## Front end and back end

`log/slog` has two halves:

- the **front end**, `*slog.Logger`, with methods like `InfoContext`. It is a standard-library type and will not
  change: Go's compatibility promise covers it.
- the **back end**, anything implementing the `slog.Handler` interface (four methods: `Enabled`, `Handle`,
  `WithAttrs`, `WithGroup`). The logger turns each call into a `slog.Record` and hands it to the handler, which
  decides the format, what to drop or add, and where the bytes go.

~~~mermaid
flowchart LR
  A["your code<br/>s.log.InfoContext(ctx, …)"] --> B["*slog.Logger<br/>front end (stdlib)"]
  B --> C["slog.Handler<br/>back end (dx-common-go)"]
  C --> D["correlation · error facts · redaction"] --> E["JSON or console"] --> F["stderr → collector"]
~~~

If you know the Linux kernel: programs call `read()` and `write()`, which never change, and each filesystem plugs in
behind them by filling a `struct file_operations`. `slog.Handler` is the same idea. Your code only ever touches the
front end, so the SDK can change everything behind it (a faster encoder, shipping logs over OpenTelemetry) and your
service does not change.

That is why a DX service never imports a logging library such as zap. The lint configuration refuses it.

Further reading: [the slog announcement](https://go.dev/blog/slog), the
[package documentation](https://pkg.go.dev/log/slog), and the
[guide to writing handlers](https://github.com/golang/example/tree/master/slog-handler-guide).

## Where the logger comes from

`platform/bootstrap` builds the logger from `log_level` and `log_format` and gives it to you as `app.Logger`. Pass it
to the components that log, like any other dependency:

~~~go
type Service struct {
    repo Repository
    log  *slog.Logger
}

func NewService(repo Repository, log *slog.Logger) *Service {
    return &Service{repo: repo, log: log}
}

// in Wire:
svc := widgets.NewService(repo, app.Logger)
~~~

Do not put a logger in a context, and do not read `slog.Default()` in service code. A dependency you can see in the
constructor is a dependency a test can replace.

## Context carries the correlation

Every boundary in the platform adds identifiers to the context before your code runs:

| You are in | Your lines carry |
|---|---|
| an HTTP handler | `request_id`, and `user_id` once the caller is authenticated |
| a gRPC method | the caller's `request_id` |
| an event consumer | `topic`, `group`, `event_id` |
| a worker (`app.Go`, `app.Background`) | `worker` |
| an executor task | `task` |
| anything traced | `trace_id`, `span_id` |

So always use a `*Context` method when you have a context. `s.log.Info(...)` without one loses all of it.

To add your own identifier for everything below a point:

~~~go
ctx = dxlog.With(ctx, slog.String("order_id", order.ID))
return s.payments.Charge(ctx, order) // the payment's lines carry order_id
~~~

Request ids join the lines of one request. Trace ids join one request's work across services, HTTP and events.

## Errors

~~~go
if err := s.mail.Send(ctx, msg); err != nil {
    s.log.WarnContext(ctx, "welcome mail not sent", slog.String("user_id", id), dxlog.Err(err))
}
~~~

`dxlog.Err(err)` is the one way to log an error. If the error was built with `perrors.Dependency(name, target, err)`,
or is a gRPC status or a timeout, the line gains `dependency`, `target`, `grpc_code` or `timeout` to filter on.

**Return errors; do not log them too.** An error returned from an HTTP handler is logged once by the platform, with
the request id and status, at the right level. Logging it at the call site as well produces two lines for one
failure. Log where you **handle** an error (you retry, skip or degrade), not where you pass it on.

## Levels

| Level | When |
|---|---|
| Error | Something is broken and a person has to act: a bug, data that no longer agrees, a retry that gave up. |
| Warn | A failure that was handled (retried, degraded, skipped) and needs no action yet. |
| Info | One line per business state change, and start-up facts. |
| Debug | Detail for troubleshooting. Off in production. |

A 4xx response is the client's mistake: it is neither Warn nor Error.

## Redaction

The platform drops attributes with secret-bearing keys (`authorization`, `password`, `token`, `client_secret`,
`api_key`, …) and masks `Bearer <token>` in any string or error. That is a safety net. Still never log:

- tokens of any kind, passwords, cookies, private keys, DSNs with credentials, payment secrets;
- names, full email addresses (mask them: `p***@acme.in`), or free text a user typed;
- unredacted model prompts or tool results;
- whole request or response bodies.

Log a safe identifier, a classification or a byte count instead.

## Cardinality

High-cardinality values (ids) are fine in logs, never as metric labels. Even in logs, avoid uncontrolled client
strings: they cost storage and can inject fake lines.

## Testing log output

`logtest` records what a component logs through the real pipeline, redaction included:

~~~go
func TestWelcomeMailFailureIsLogged(t *testing.T) {
    log, rec := logtest.New(t)
    svc := users.NewService(repo, failingMail{}, log)

    _ = svc.Register(ctx, input)

    e, ok := rec.Find("welcome mail not sent")
    if !ok {
        t.Fatalf("no line; got %v", rec.Lines())
    }
    if e.Level != "warn" {
        t.Errorf("level = %s, want warn", e.Level)
    }
}
~~~

A test that does not care about logs passes `slog.New(slog.DiscardHandler)`.

## Exercise

Add logs to a create workflow at its handling boundary: one Info line when the entity is created, one Warn line when
a side effect (an email, an event) fails but the create succeeds. Use `logtest` to assert that:

1. the Info line has the entity id and the `request_id` you put on the test context with `dxlog.With`;
2. the Warn line has `error`;
3. a bearer token placed in the error text appears nowhere in `rec.Lines()`.

## Check yourself

- What is the difference between `*slog.Logger` and `slog.Handler`, and which one does a service see?
- Why does `s.log.Info(...)` lose the request id while `s.log.InfoContext(ctx, ...)` keeps it?
- Where should one error be logged, and why not twice?
- Why does the SDK, not each service, decide the log format?
- What belongs in an audit event instead of a diagnostic log?

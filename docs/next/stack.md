---
title: The stack and profiles (dev-next)
sidebar_label: The stack and profiles
description: "How a next-gen service says which infrastructure it needs, and the Go behind it: drivers as data, profiles as values, a generic accessor, panics turned into boot errors, and start-up in dependency waves."
---

# The stack and profiles

**Status: In development** on dx-common-go's `dev-next` branch ([what is dev-next?](index.md)). Services on `dev`
open their database, cache and broker with `bootstrap.Deps`, as taught in
[Bootstrap, configuration, HTTP, and gRPC](../new-service/02-bootstrap-transports.md); that still works on `dev-next`,
and this lesson is the way that replaces it.

A service needs infrastructure: a database, perhaps a cache, a message broker, file storage, a search engine, a way
to check who is calling. It should not have to know how to connect to each one, how to tell whether each is healthy,
or in which order to close them. With **the stack**, the service says *which kinds* of infrastructure it uses; the
SDK picks *which product* provides each kind, from defaults the configuration file can change.

The first half of this lesson is how to use it. The second half is how it is built, because the Go techniques in it
(functions stored in structs, values that copy themselves, a generic accessor, `recover`, work started in parallel
waves) are ones you will use in your own code. For the complete reference of every `stack.Profile`, `stack.Driver`,
and `style.Config` parameter (plus step-by-step custom profile guides), see
[Profiles Reference](https://datakaveri.github.io/dx-common-go-docs/next/profiles) and
[SDK Architecture](https://datakaveri.github.io/dx-common-go-docs/next/architecture) in `dx-common-go-docs`. The
other reference pages are
[The stack](https://datakaveri.github.io/dx-common-go-docs/next/stack),
[Response styles](https://datakaveri.github.io/dx-common-go-docs/next/response-styles) and the
[Quick start](https://datakaveri.github.io/dx-common-go-docs/next/quickstart) in dx-common-go-docs.

## Three words

| Word | Meaning | Examples |
|---|---|---|
| **Kind** | A kind of infrastructure a service can use. | `database`, `cache`, `events`, `storage`, `search`, `identity`, `api` |
| **Driver** | One product, or one implementation, that provides a kind. | `redis` or `memory` for `cache`; `minio`, `s3` or `memory` for `storage` |
| **Profile** | A named set of drivers, and which of them are on by default. | `plain`, `dx`, or your own |

Logging (`log/slog`) and telemetry are always on; they are not kinds and need no switch.

The SDK has two built-in profiles. `plain` is for any JSON API: PostgreSQL and plain JSON responses are on by default,
and nothing in it knows about the DX platform. `dx` is for DX services: PostgreSQL, the DX login check and the DX
response envelope are on by default. All 26 DX services use the same `dx` profile; they differ only in what their
configuration turns on.

## A whole service

This is the SDK's quick-start example, a complete JSON API on PostgreSQL (`examples/quickstart` in dx-common-go):

```go
func main() {
	bootstrap.Run(bootstrap.Spec[Config]{
		Name:    "quickstart",
		Profile: profile.Plain(), // PostgreSQL, plain JSON, standard errors
		Deps: func(*Config) bootstrap.Deps {
			return bootstrap.Deps{Migrations: bootstrap.Migrations(migrations, "migrations", "schema_migrations_quickstart")}
		},
		Wire: func(_ context.Context, app *bootstrap.App[Config]) (http.Handler, error) {
			notes := dxsql.NewRepo[note](app.Database(), dxsql.WithTable[note]("notes"))
			api := &api{notes: notes}
			return httpx.NewRouter(httpx.RouterSpec{Base: "/api", App: app},
				httpx.Routes("/notes",
					httpx.POST("", httpx.Handle(api.create), httpx.Public()),
					httpx.GET("", httpx.Handle(api.list), httpx.Public()),
					httpx.GET("/{id}", httpx.Handle(api.get), httpx.Public()),
				)), nil
		},
	})
}
```

The code names a profile once. Everything else about the infrastructure is in `config.yaml`, in the `stack:` block.
This one uses MinIO and Redis, which are *opt-in* drivers (their client libraries are large; see the end of the
lesson), so this service's `main` would add them: `Profile: profile.Plain().With(redisdriver.Redis, s3driver.MinIO)`.

```yaml
stack:
  storage: minio                       # on, with the minio driver
  cache: {use: redis, optional: true}  # on, and the service may start without it
  search: off                          # off, even if the profile turns it on

redis:
  addr: localhost:6379
minio:
  endpoint: localhost:9000
  bucket: notes
  # access keys come from the environment: MINIO_ACCESS_KEY_ID, MINIO_SECRET_ACCESS_KEY
```

Each driver reads its own settings block (`redis:`, `minio:`). An environment variable `STACK_<KIND>` overrides the
file, so the same binary can run with everything in memory for a test or a demo:

```bash
STACK_CACHE=memory STACK_STORAGE=memory go run .
```

To see what would run without starting anything:

```bash
go run github.com/datakaveri/dx-common-go/cmd/dx stack      # from the service's root
```

`dx stack` runs the service's main package (`./cmd/server`, or `.`) with `DX_BOOT_MODE=config-check`, which you can
also set yourself, as a deployment check does:

```bash
DX_BOOT_MODE=config-check go run .
```

```text
profile plain — plain JSON API on PostgreSQL
KIND       DRIVER                                CHOSEN BY  START WAVE  ALSO AVAILABLE
database   postgres (PostgreSQL)                 profile    1
cache      redis (Redis)                         config     1           memory
...
```

## Asking for a component

`Wire` asks `app` for each kind it uses. What comes back is an interface, so the code never names Redis or MinIO:

```go
db := app.Database()                     // dxsql.DB
tx := app.Transactions()                 // dxsql.Manager: Do, DoRetry, Lock
cache := app.Cache().Namespace("notes")  // cache.Cache
files := app.Storage()                   // storage.Store
index := app.Search().Index("notes")     // search.Index
bus := app.Events()                      // events.Bus
```

If `Wire` asks for a kind that is off, the service does not start, and the error says which line of `config.yaml`
turns it on:

```text
cache is not enabled, but the application uses it. Turn it on in config.yaml:

  stack:
    cache: memory

Drivers in profile "plain": memory
```

`App` also has the fields `app.DB` and `app.Tx`. They hold the same values, but a field cannot complain: when the
database is off, `app.DB` is simply `nil`, and the mistake shows up later as a nil-pointer panic on the first query,
inside a request. `app.Database()` and `app.Transactions()` stop the start-up instead, with the fix spelled out.
Prefer the methods.

A kind marked `optional: true` is the one exception: if it fails to start, the service starts anyway and the method
returns `nil`. Your code must then check for `nil` and run without it, so use `optional` only when the service really
has a way to work without that component.

## How it is built

The rest of the lesson reads the SDK's code: `platform/stack` and `platform/bootstrap/stack.go` on `dev-next`.

### A driver is data plus one function

A driver could have been an interface with methods `Name()`, `Open()`, `Check()` and `Close()`. It is a struct
instead, with function-typed fields (shortened from `platform/stack/stack.go`):

```go
type Driver struct {
	Kind     Kind
	Name     string
	Summary  string
	Needs    []Kind                                            // kinds that must start first
	Defaults map[string]any                                    // settings defaults
	Config   func() any                                        // for config-check; optional
	Open     func(ctx context.Context, env *Env) (*Unit, error) // build and connect
}

type Unit struct {
	Value any                             // what app.Cache() and the others return
	Check func(context.Context) error     // readiness; nil = nothing to check
	Close func(context.Context) error     // shutdown; nil = nothing to release
}
```

Three things follow from this choice:

- **A driver is one value.** You can write one as a package-level variable, in a few lines, without declaring a new
  type and its methods. Most of a driver is data (name, summary, defaults), which is easier to read as a struct
  literal than as methods that each return a constant.
- **Optional parts are just `nil`.** A memory cache has nothing to close, so it leaves `Close` as `nil`, and the SDK
  checks for `nil` before calling. With an interface, every driver would need empty methods.
- **The hard part stays a function.** `Open` returns a `Unit` whose `Check` and `Close` are usually method values
  of the client it opened (`Check: client.Ping`). A *method value* is a method bound to its receiver, so
  `client.Ping` is a `func(context.Context) error` that remembers which client to ping.

Use an interface when many types must behave alike over a long life. Use a struct of functions when you have one
value made of a little behaviour and a lot of description.

### A profile is a value that copies itself

`profile.Plain()` returns a `stack.Profile`, and its methods return a new profile rather than changing the old one:

```go
mine := profile.Plain().Named("orders").
	Enable(stack.API, "envelope").
	Enable(stack.Identity, "keycloak")
```

The profile holds maps:

```go
type Profile struct {
	name    string
	summary string
	drivers map[Kind]map[string]Driver
	enabled map[Kind]choice
}
```

Here is the trap. Copying a struct copies its fields, and a map field is only a reference to the map's data, so a
copied `Profile` would share its maps with the original. If `Enable` wrote into `p.enabled` directly, enabling
something on `mine` would also enable it on every other profile built from the same `profile.Plain()` value. So every
method clones first, map by map, including the maps inside the map:

```go
func (p Profile) clone() Profile {
	c := Profile{name: p.name, summary: p.summary,
		drivers: make(map[Kind]map[string]Driver, len(p.drivers)),
		enabled: maps.Clone(p.enabled)}
	if c.enabled == nil {
		c.enabled = map[Kind]choice{}
	}
	for k, m := range p.drivers {
		c.drivers[k] = maps.Clone(m) // the inner maps too, or they are shared
	}
	return c
}

func (p Profile) Enable(k Kind, driver string) Profile {
	if _, ok := p.drivers[k][driver]; !ok {
		panic(fmt.Sprintf("stack: profile %q has no %s driver %q (have %v)", p.name, k, driver, p.DriverNames(k)))
	}
	c := p.clone()
	c.enabled[k] = choice{driver: driver}
	return c
}
```

The receiver is a value (`p Profile`, not `p *Profile`), which tells the reader that the method does not change `p`.
`Enable` panics on a driver the profile does not offer, because a profile is built once in code at start-up, so the
mistake is the programmer's, it is found on the first run, and it should never be handled at run time.

### One generic accessor

`app.Cache()`, `app.Storage()` and the others are one line each, because they share one generic function:

```go
func (a *App[C]) Cache() cache.Cache { return Use[cache.Cache](a, stack.Cache) }

func Use[T any, C config.Configurer](a *App[C], k stack.Kind) T {
	var zero T
	if a.stack == nil {
		panic(&stack.NotEnabledError{Kind: k})
	}
	v, ok := a.stack.Value(k)
	if !ok {
		panic(a.stack.NotEnabled(k)) // the kind is off
	}
	if v == nil {
		return zero // optional, and it failed to start
	}
	t, ok := v.(T)
	if !ok {
		panic(fmt.Sprintf("bootstrap: the %s driver returned a %T, which is not a %T", k, v, zero))
	}
	return t
}
```

The stack stores every handle as `any`, because it cannot know the types of kinds that a profile adds. `Use` puts
the type back: `v.(T)` is a type assertion, and its two-result form (`t, ok :=`) reports a mismatch instead of
panicking with a bare runtime error, so the SDK can panic with a message that names the driver. `var zero T` is how
generic code gets the zero value of a type it does not know: `nil` for an interface, which is what an optional
component that failed should give.

`Use` is exported, so a kind your own profile adds is read the same way:
`bootstrap.Use[Ledger](app, "ledger")`.

### Panic inside, error outside

`Use` panics when a kind is off. Libraries should not usually panic, so why here?

Because of how it is called. `Wire` reads several components in one expression, such as
`dxsql.NewRepo[note](app.Database(), …)`. If every accessor returned `(value, error)`, each of those lines would need
its own `if err != nil`, for a mistake that can only happen at start-up and only ever has one answer: fix the
configuration. So the accessors panic with a typed value, and the SDK turns that panic back into an ordinary error
around the call to `Wire`:

```go
func callWire[C config.Configurer](ctx context.Context, wire func(context.Context, *App[C]) (http.Handler, error),
	app *App[C]) (h http.Handler, err error) {
	defer recoverMissing(&err)
	return wire(ctx, app)
}

func recoverMissing(err *error) {
	r := recover()
	if r == nil {
		return
	}
	switch e := r.(type) {
	case *stack.NotEnabledError:
		*err = e
	case *noDatabaseError:
		*err = e
	default:
		panic(r) // not ours: a real bug, let it crash
	}
}
```

Four details make this safe:

- `recover` only stops a panic when it is called directly by a deferred function, which is why `recoverMissing` is
  the deferred call itself, not a helper that it calls.
- `callWire` has a **named result** `err`. A deferred function can change named results after `return` has run,
  so `recoverMissing` receives `&err` and writes the boot error into what `callWire` returns.
- The type switch recovers **only the SDK's own error types**. Anything else, a nil map write in your code for
  example, is panicked again, so real bugs are never hidden.
- The same wrapper runs around `Spec.GRPC`, so the accessors behave the same in gRPC set-up code.

The panic never crosses the package boundary as a panic: inside the SDK it is a shortcut, and outside it is an error
with a message. That is the rule to copy. Go's own `encoding/json` uses the same pattern inside its encoder.

### Starting in waves

Some drivers need another component first. A driver says so in `Needs`, and the stack sorts the components into
**waves** (levels): wave 1 needs nothing, wave 2 needs only things in wave 1, and so on. The sort repeatedly takes
every component whose needs are all placed:

```go
for len(remaining) > 0 {
	var level, rest []Component
	for _, c := range remaining {
		ready := true
		for _, need := range c.Driver.Needs {
			if !placed[need] {
				ready = false
			}
		}
		if ready {
			level = append(level, c)
		} else {
			rest = append(rest, c)
		}
	}
	if len(level) == 0 {
		return fmt.Errorf("stack: these components need each other, so none can start first: %s", …)
	}
	for _, c := range level {
		placed[c.Kind] = true
	}
	levels = append(levels, level)
	remaining = rest
}
```

If a pass places nothing, the remaining components need each other in a circle, and the start-up stops with their
names. This is a *topological sort*: an ordering in which everything comes after what it depends on.

The components of one wave do not depend on each other, so they open in parallel:

```go
results := make([]result, len(wave))
var wg sync.WaitGroup
for i, c := range wave {
	// … build env for c …
	wg.Go(func() {
		start := time.Now()
		u, err := open(ctx, c.Driver, env)
		results[i] = result{comp: c, unit: u, err: err, took: time.Since(start)}
	})
}
wg.Wait()
```

`wg.Go` (Go 1.25) adds one to the group, runs the function in a goroutine and marks it done when it returns. Each
goroutine writes only to its own element `results[i]`, so no mutex is needed: different elements of a slice are
different memory. Since Go 1.22, `i` and `c` are fresh variables in each loop iteration, so each goroutine sees its
own. The results are read only after `wg.Wait()`, and the wait is what makes the writes visible to the reading
goroutine.

If a required component fails, everything already opened is closed again, newest first, and the start-up stops
with every failure of that wave joined into one error (`errors.Join`). `open` itself recovers a panic inside a
driver's `Open` and turns it into an error naming the driver, so a bug in someone else's driver fails the start-up
with a name instead of crashing it with a stack trace.

At shutdown the components close in reverse order of starting, with `slices.Backward`, so nothing is closed while
something that needs it is still running.

## Response styles

The `api` kind is the response style: how a handler's result and errors look on the wire. Handlers return values
and errors; they never write JSON, so changing the style changes no handler.

| Style | Success | Error |
|---|---|---|
| `plain` | the result itself | RFC 9457 problem details (`application/problem+json`) |
| `envelope` | the result with fixed fields of your choosing, set in config | your own key names |
| `dx` | the DX envelope, exactly as on `dev` | `urn:dx` error types |

## A lesson from building it: tests leak into go.sum

The first version of bootstrap's tests imported the built-in profiles, to test with real drivers. Then a DX service
ran `go mod tidy`, and its `go.sum` grew lines for the AWS SDK and the Elasticsearch client, which the service does
not use.

The reason: `go mod tidy` records checksums for everything needed to run `go test all`, and that includes **the
test imports of the packages you import**. A service imports `platform/bootstrap`; bootstrap's tests imported
`platform/profile`; the profiles import the S3 and Elasticsearch drivers. So the heavy clients reached every
service's `go.sum`, though never its binary.

The fix was to give bootstrap's tests small drivers written inside the test file (an in-memory cache, a storage
driver that only checks its bucket setting, and so on). The real drivers are tested in `platform/profile`'s own
tests. The rule for any library: **its tests should import as little as its code does**, because the tests of a
library are part of every user's dependency checksums.

## The same leak, one level up: the binary

Moving dx-user-go onto `profile.DX()` changed nothing a caller could see, but its binary grew from 55 MB to 89 MB, and
it linked 1,684 packages instead of 712. It uses only PostgreSQL.

The reason is how Go decides what goes into a binary. The linker keeps every function that can be reached from
`main`, and from the values package-level variables start with. Each built-in driver is such a variable, and its
`Open` function calls its client library. `profile.DX()` put every driver into the profile, so every client
library was reachable, whatever `config.yaml` would later turn on. The configuration is read when the program
runs; the linker decides when it is built.

To find which drivers were heavy, a small program called each driver's `Open` function on top of a 42 MB service:

| Driver | Adds |
|---|---|
| Elasticsearch | 16.8 MB |
| S3 and MinIO | 10.1 MB |
| Redis | 5.5 MB |
| RabbitMQ | 0.6 MB |

(The first attempt only wrote `var _ = s3.Open`, and every driver seemed to add nothing: the compiler drops a value
nobody uses. The program has to really use the function, for example by printing it.)

The fix moved those four drivers (`drivers/elastic`, `drivers/s3`, `drivers/redis`, `drivers/amqp`) into nested Go
modules of their own, and a service imports and adds only the ones it uses:

```go
Profile: profile.DX().With(s3driver.MinIO),
```

The profiles still know all four by name, so `dx stack` lists them as `(opt-in)`, and a `config.yaml` that turns one on
without the import stops the start-up with the exact module to import. `dx-user-go` dropped back to 55.3 MB, and core
`dx-common-go/go.mod` plus `examples/quickstart/go.mod` carry zero AWS, Elasticsearch, Redis, or RabbitMQ dependencies.
Driver tests live inside their own `drivers/*` modules so test-only imports never pollute a plain service's `go.sum`
either.

The rule: in Go, **a choice made at run time is paid for at build time**. Whatever a configuration file might switch
on is compiled into every binary. To make a heavy option truly optional, make it an import.

## Exercise

Starting from `examples/quickstart` in dx-common-go:

1. Run it with `DX_BOOT_MODE=config-check` and read the table. Then add `stack: {cache: memory}` to `config.yaml`
   and run it again. Which column changed?
2. Write a driver for a new kind, `stack.Kind("counter")`, whose `Value` is a `*Counter` with an `Add(ctx, name)`
   method that stores counts in a database table. Give it `Needs: []stack.Kind{stack.Database}` and read the
   database with `env.Use(stack.Database)`. Name the driver `table`, offer it with
   `profile.Plain().With(counterDriver)`, turn it on in `config.yaml` (`stack: {counter: table}`), and check with
   `config-check` that it is in wave 2.
3. Read it in `Wire` with `bootstrap.Use[*Counter](app, "counter")`, and count each note created.
4. Set `counter: off` and start the service. Read the error. Then make it `{use: table, optional: true}`, stop
   PostgreSQL, and decide what your handler should do when the counter is `nil`.

## Check yourself

- What is the difference between a kind, a driver and a profile? Where is each chosen?
- Why do `Profile`'s methods clone the maps before changing them? What would go wrong without it?
- When is a struct of functions a better choice than an interface?
- Why does `Use` panic instead of returning an error, and where does that panic become an error?
- Why must `recoverMissing` re-panic values it does not recognise?
- Why can the goroutines in a start-up wave write into `results` without a mutex?
- Why is `app.Database()` better than `app.DB`?
- How did a test file in bootstrap change the `go.sum` of a service that never runs those tests?

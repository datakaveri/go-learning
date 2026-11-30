---
title: Case Study — Concurrent Keycloak Lookups
sidebar_label: Case Study — Concurrent Lookups
description: Making dx-user-go's per-row Keycloak lookups concurrent with goroutines, WaitGroups, a mutex and a semaphore — the bugs found on the way, and tuning the HTTP client underneath.
---

# Case study: concurrent Keycloak lookups

**Status: In development.** The changes are on dx-user-go branch [`optimization`](https://github.com/datakaveri/dx-user-go/tree/optimization):
- commit `7e20494` — Keycloak HTTP client tuning;
- commit `cdb5f61` — concurrent `Lookup`.

They are tested but not yet merged to `dev`.

Read [Concurrency](../module-2-intermediate/01-concurrency.md) first. This lesson applies those tools to a real service.

## Learning goals

After this lesson you can:

- spot a sequential I/O loop that can safely run concurrently;
- combine two levels of goroutines (per item, and per call inside an item), each with its own `sync.WaitGroup`;
- bound concurrency with a buffered-channel semaphore, and explain what the bound protects;
- recognise three concurrency bugs that compile and pass `go vet`, and catch them with `go test -race`;
- tune an `http.Transport` from a measurement instead of a guess.

## 1. The problem

Organisation admins see lists of requests: join requests, and provider-role requests. Each row needs the requester's **current roles** and **account state**, which live only in Keycloak (the login server).

`dx-user-go/internal/userfacts/userfacts.go` → `Lookup` collects them. It is called **once per page** with every user ID on that page, and loops over them. For each user it makes two Keycloak calls, to two different endpoints:

```go
u, err := dir.GetUser(ctx, id)                     // GET /users/{id}
roles, err := dir.ListEffectiveRealmRoles(ctx, id) // GET /users/{id}/role-mappings/realm/composite
```

The original loop did them one after another, one user at a time:

```text
user 1:  GetUser ──wait──▶  roles ──wait──▶
user 2:                                      GetUser ──wait──▶  roles ──wait──▶
...
```

With **N** users on the page that is **2N waits in a row**. A page can hold up to 100 users, so up to 200 sequential round trips to Keycloak.

## 2. What can run at the same time?

Two independent questions:

1. **Inside one user:** do `GetUser` and `ListEffectiveRealmRoles` depend on each other? **No.** Different endpoints, and neither needs the other's answer. They can overlap.
2. **Across users:** does looking up user 2 depend on user 1? **No.** They can overlap too.

The two calls are not merged into one request. The roles the UI needs are the *effective* ones, including those inherited through `default-roles-*`, and the service reads them from the `composite` endpoint for exactly that reason. The comment on `UserService.Profile` (F16) records the bug that directly-assigned roles alone caused. So the saving comes from overlapping the waits, not from fewer calls.

## 3. The implementation

The committed version (`cdb5f61`), with comments condensed:

```go
func Lookup(ctx context.Context, dir Directory, userIDs []string) map[string]Facts {
    out := make(map[string]Facts, len(userIDs))
    tried := make(map[string]bool, len(userIDs))

    var oWG sync.WaitGroup // outer: waits for every user goroutine
    var mu sync.Mutex      // guards out — ONE mutex, shared by all user goroutines

    // users in flight at once; each makes 2 calls, so at most 8*2 = 16 calls to Keycloak
    max2NCallsAgainstKeycloak := 8
    sem := make(chan struct{}, max2NCallsAgainstKeycloak)

    for _, id := range userIDs {
        var wg sync.WaitGroup // inner: waits for THIS user's two calls

        if tried[id] { // duplicates are looked up once
            continue
        }
        tried[id] = true

        sem <- struct{}{} // take a slot; blocks while 8 users are in flight
        oWG.Add(1)

        go func() {
            defer oWG.Done()
            defer func() { <-sem }() // give the slot back

            var u *keycloak.User
            var guErr, lrError error
            var roles []string

            wg.Add(2)
            go func() { defer wg.Done(); u, guErr = dir.GetUser(ctx, id) }()
            go func() { defer wg.Done(); roles, lrError = dir.ListEffectiveRealmRoles(ctx, id) }()
            wg.Wait() // both calls done before reading u / roles

            if guErr != nil || u == nil || lrError != nil {
                return // same rule as before: drop this user, keep the page
            }
            if roles == nil {
                roles = []string{}
            }

            mu.Lock()
            out[id] = Facts{Roles: roles, Enabled: u.Enabled}
            mu.Unlock()
        }()
    }

    oWG.Wait() // every user done before returning out
    return out
}
```

### Why each piece is there

| Piece | Without it |
|---|---|
| **Inner `wg`**, declared **inside** the loop: one per user | The user goroutine would read `u` and `roles` while the two calls are still writing them. |
| **Outer `oWG`** | `Lookup` would `return out` while user goroutines are still filling it. |
| **`sem`**: a buffered channel used as a semaphore | A 100-user page would start 100 goroutines × 2 calls = **200 simultaneous requests** to Keycloak from one page load. |
| **`mu`**, declared **outside** the loop: one for all | Several user goroutines would write the map at once → `fatal error: concurrent map writes`. |
| **`tried`** with no lock | Nothing to add: it is only touched by the loop itself, never inside a goroutine. |

Two smaller points:

- **Capturing `id` is safe.** Since Go 1.22 each loop iteration has its own `id`, so the goroutines don't all see the last one.
- **The semaphore is taken before the goroutine starts,** so the loop itself pauses when 8 users are in flight. No goroutine is created just to sit and wait.

:::info[Naming a limit]
`max2NCallsAgainstKeycloak` holds the number of **users** in flight (8). The number of **calls** in flight is 2 × 8 = 16. When you name a limit, name what it counts.
:::

### Why a channel semaphore, not `errgroup`?

`errgroup` with `g.SetLimit(8)` does the same job in fewer lines (see the worker pool in [Concurrency](../module-2-intermediate/01-concurrency.md)). It adds two things this code does not need:

- returning the first error;
- cancelling the others on failure.

`Lookup` deliberately ignores per-user errors: an unresolvable user is just dropped. Either is fine. The plain version keeps every moving part visible, which is useful while learning.

On Go 1.25+, `sync.WaitGroup.Go(f)` removes the `Add`/`Done` pairs:

```go
wg.Go(func() { u, guErr = dir.GetUser(ctx, id) })
wg.Go(func() { roles, lrError = dir.ListEffectiveRealmRoles(ctx, id) })
wg.Wait()
```

## 4. The arithmetic

N = users on the page, t = time for one Keycloak call, L = 8.

| | Keycloak calls | Waits in a row | Time |
|---|---|---|---|
| before | 2N | 2N | ≈ 2N × t |
| after | **2N (unchanged)** | ⌈N / L⌉ | ≈ ⌈N / 8⌉ × t |

The best-case speed-up is up to **16×**: 2 (the two calls overlap) × 8 (users in parallel). For a 100-user page, 200 waits become 13.

Real requests gain somewhat less: each round waits for its slowest call, and Keycloak may slow down under 16 concurrent requests.

The cost is load: in-flight calls per request go from **1** to **up to 16**. That trade-off is exactly what the semaphore controls.

## 5. Three bugs the compiler did not catch

All three compiled and passed `go vet`. Each was caught by a test, two of them only with `-race`.

### Bug 1 — a nil WaitGroup pointer

```go
var wg *sync.WaitGroup // a pointer that was never set: nil
wg.Add(2)              // panic: invalid memory address or nil pointer dereference
```

`sync.WaitGroup` is used as a **value**. Its zero value is ready to use, the same as `sync.Mutex`. Declare it `var wg sync.WaitGroup`.

**Caught by:** the existing unit test, which panicked.

### Bug 2 — a mutex declared inside the loop

```go
for _, id := range userIDs {
    var mu sync.Mutex // a NEW mutex every iteration
    ...
    go func() { mu.Lock(); out[id] = ...; mu.Unlock() }()
}
```

A mutex only excludes goroutines that use **the same** mutex. Here every user goroutine locked its own, so none ever waited, and several still wrote `out` at the same moment.

Rule: **declare a mutex in the same scope as the data it guards.** `out` is created once, outside the loop, so its mutex must be too.

**Caught by:** a 200-user stress test under `go test -race` → `fatal error: concurrent map writes`. The package's own test had only two users and did not trigger it.

### Bug 3 — a test fake that was not goroutine-safe

```go
type stubDir struct{ calls int }
func (s *stubDir) GetUser(...) { s.calls++ /* ... */ }
```

`s.calls++` is read, add, write: three steps. Two goroutines can interleave them and lose a count. It was harmless while `Lookup` was sequential, and became a data race once `GetUser` ran concurrently. Fix:

```go
calls atomic.Int32 // s.calls.Add(1) to count, dir.calls.Load() to read
```

**Caught by:** `go test -race` on the existing test.

**Lesson:** when you make code concurrent, its **test fakes** become concurrent too.

### How the stress test was run without adding it to the repository

Go's `-overlay` flag adds or replaces files at build time only. Useful for trying a test, or a candidate fix, against someone's branch without editing it:

```bash
# overlay.json: {"Replace": {"<repo>/internal/userfacts/stress_test.go": "/path/to/stress_test.go"}}
go test -race -run TestLookupStressManyUsers -overlay=overlay.json ./internal/userfacts/
```

## 6. The HTTP client underneath

Concurrency changes how many requests the Keycloak client sends at once, so its connection pool was tuned too (`7e20494`, `internal/keycloak/admin.go` → `New`):

```go
func New(cfg config.KeycloakConfig) *Client {
    tr := http.DefaultTransport.(*http.Transport).Clone()
    tr.MaxIdleConnsPerHost = 32           // idle connections kept for reuse (saves a TCP+TLS handshake)
    tr.MaxConnsPerHost = 64               // hard ceiling on connections to Keycloak, process-wide
    tr.IdleConnTimeout = 60 * time.Second // drop idle connections before the server does

    return &Client{cfg: cfg, http: &http.Client{Timeout: 10 * time.Second, Transport: tr}}
}
```

### Two different timeouts

| Setting | Limits | When exceeded |
|---|---|---|
| `http.Client.Timeout` (10 s) | one whole request: connect, send, wait, read the body | the request fails with an error |
| `Transport.IdleConnTimeout` (60 s) | how long an **unused** pooled connection is kept | it is quietly closed; the next request opens a new one |

### Why 60 seconds: measure, don't guess

The client should drop idle connections **before** the server does. Otherwise a request can be written onto a connection the server has just closed. Go automatically retries that only for idempotent requests such as GET, so a Keycloak admin write (role grant, user update) could fail.

The server's limit was not documented anywhere visible, so it was measured. A small Go program:
1. opened a connection with a GET;
2. stayed idle for W seconds;
3. sent a second GET and used `net/http/httptrace` (`GotConnInfo.Reused`) to see whether the same connection was reused.

Each W ran in parallel on its own connection, over HTTP/2 and HTTP/1.1.

| Idle time | Connection reused? |
|---|---|
| up to 74 s | yes |
| 75 s and above | no — the server had closed it |

The dev Keycloak closes idle connections at **75 s**, which matches nginx's default `keepalive_timeout`. Go's default `IdleConnTimeout` is 90 s, above that; 60 s sits safely below it. Production may differ and should be measured the same way.

### Where the pool settings matter

- **HTTP/2:** the dev Keycloak answers over HTTPS with HTTP/2, which runs many requests over **one** multiplexed connection. There, `MaxIdleConnsPerHost` barely matters.
- **HTTP/1.1** (e.g. a plain `http://keycloak:8080` inside a cluster): each in-flight request needs its own connection. Go's default of **2** idle connections per host would force new connections whenever more than 2 calls overlap, which this change now does.
- **`MaxConnsPerHost: 64`** caps connections across **all** concurrent requests in the process. The semaphore only caps one `Lookup` call.

## Exercises

1. **Name the limit.** Rename `max2NCallsAgainstKeycloak` to say what it counts, make it a `const`, and write the comment that relates it to the 16 in-flight calls.
2. **errgroup version.** Rewrite `Lookup` with `errgroup.Group` and `SetLimit`. Which lines disappear? What do you gain or lose by using `errgroup.WithContext` here, given that `Lookup` ignores per-user errors?
3. **Lock-free results.** Replace the mutex with a slice of results indexed by user position, built into the map after `oWG.Wait()`. Run it under `-race` with 200 users.
4. **Reproduce bug 2.** Move `var mu sync.Mutex` back inside the loop, run the 200-user stress test with and without `-race`, and explain why the two-user test never failed.
5. **The other caller.** `service.UserService.Profile` (`internal/service/user.go`) makes the same two calls in sequence for `GET /user`. Apply Level 1 only (no semaphore). Why is no limit needed there?

## Check yourself

- Why does the number of Keycloak **calls** stay at 2N while the response time drops?
- What exactly does the semaphore protect, and why doesn't it protect Keycloak from many concurrent HTTP requests? What does?
- Why must the inner WaitGroup live inside the loop but the mutex outside it?
- Which of the three bugs would `go vet` have caught? Which needed `-race`, and why?
- Why should `IdleConnTimeout` be below the server's idle timeout, and how would you find the server's value?

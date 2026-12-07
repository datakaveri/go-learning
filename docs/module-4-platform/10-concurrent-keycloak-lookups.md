---
title: Case Study — Concurrent Keycloak Lookups
sidebar_label: Case Study — Concurrent Lookups
description: How dx-user-go looks up request owners in Keycloak concurrently — goroutines at two levels, a buffered-channel semaphore, WaitGroups and a mutex.
---

# Case study: concurrent Keycloak lookups

**Status: Implemented.** Merged into dx-user-go `dev`: [PR #28](https://github.com/datakaveri/dx-user-go/pull/28), merge commit `68e95bd`, source in [`internal/userfacts`](https://github.com/datakaveri/dx-user-go/tree/dev/internal/userfacts). Not yet released to `main` or deployed.

Before this lesson, read:
- [Concurrency](../module-2-intermediate/concurrency)
- [Buffered Channels and Semaphores](../module-2-intermediate/buffered-channels-semaphores)
- [sync.WaitGroup](../module-2-intermediate/waitgroup)

This lesson shows those three tools working together in one real function. The Keycloak HTTP client that these calls go through is configured for this load; that's covered in [Keycloak HTTP client configuration](keycloak-http-client).

## Learning goals

After this lesson you can:

- explain why `Lookup`'s Keycloak calls can run at the same time;
- trace how a buffered channel acts as a semaphore that limits users in flight;
- explain the job of the outer WaitGroup, the inner WaitGroup, and the mutex;
- estimate the time saved and the load added.

## 1. What `Lookup` does

Organisation admins see lists of requests, such as join requests and provider-role requests. Each row needs the requester's **current roles** and **account state**, which only Keycloak (the login server) knows.

`dx-user-go/internal/userfacts/userfacts.go` → `Lookup` gets those facts. Its callers collect every user ID on a page and call it **once**, with the whole list. For each user it makes two Keycloak calls, to two different endpoints:

| Call | Keycloak endpoint | Gives |
|---|---|---|
| `dir.GetUser(ctx, id)` | `GET /users/{id}` | the account, including `Enabled` |
| `dir.ListEffectiveRealmRoles(ctx, id)` | `GET /users/{id}/role-mappings/realm/composite` | the user's effective roles |

Previously it made these calls one after another, one user at a time. With N users that is 2N waits in a row.

### The sequential version, for reference

As it was before the change (last modified in `24a4b5e`):

```go
// Lookup returns the facts for each distinct user id.
//
// A user Keycloak cannot resolve is ABSENT from the result, and the caller
// drops that row — the Java listing does the same ("excluding from response")
// rather than failing a whole page because one requester's account is gone.
func Lookup(ctx context.Context, dir Directory, userIDs []string) map[string]Facts {
	out := make(map[string]Facts, len(userIDs))
	tried := make(map[string]bool, len(userIDs))
	for _, id := range userIDs {
		if tried[id] {
			continue
		}
		tried[id] = true
		u, err := dir.GetUser(ctx, id)
		if err != nil || u == nil {
			continue
		}
		roles, err := dir.ListEffectiveRealmRoles(ctx, id)
		if err != nil {
			continue
		}
		if roles == nil {
			roles = []string{}
		}
		out[id] = Facts{Roles: roles, Enabled: u.Enabled}
	}
	return out
}
```

Reading it top to bottom:
- **One plain loop:** each user is handled completely before the next starts.
- **Waiting twice per user:** `GetUser` must return before `ListEffectiveRealmRoles` is even sent.
- **No goroutines, so no coordination:** no semaphore, WaitGroup or mutex. `out` is written only by this one goroutine.

The concurrent version below keeps the same inputs, outputs and rules: duplicates are skipped through `tried`, a user whose lookup fails is left out, and `nil` roles become `[]`. What changes is that the waits overlap.

## 2. The idea

Two things don't depend on each other:

1. **The two calls for one user.** Different endpoints, and neither needs the other's answer, so they can run at the same time.
2. **Different users.** Looking up user 2 doesn't need user 1's result, so users can run at the same time too.

So there are goroutines at **two levels**: one per user, and inside each, one per call. A **limit** is needed on the first level, so one big page doesn't send hundreds of requests to Keycloak at once.

## 3. The implementation

As committed in `cdb5f61`:

```go
// Lookup returns the facts for each distinct user id.
//
// A user Keycloak cannot resolve is ABSENT from the result, and the caller
// drops that row — the Java listing does the same ("excluding from response")
// rather than failing a whole page because one requester's account is gone.
func Lookup(ctx context.Context, dir Directory, userIDs []string) map[string]Facts {
	out := make(map[string]Facts, len(userIDs))
	tried := make(map[string]bool, len(userIDs))

	var oWG sync.WaitGroup // outer waitgroup
	var mu sync.Mutex

	// each outer goroutine executes 2 concurrent calls inside it,
	// so for every user we have 2 calls, the outer calls themselves run parallely
	// to protect the keycloak from flooding we are setting a hard limit so that at any given time we will have at most 8*2= 16 calls to keycloak
	max2NCallsAgainstKeycloak := 8

	sem := make(chan struct{}, max2NCallsAgainstKeycloak)

	for _, id := range userIDs {
		var wg sync.WaitGroup

		if tried[id] {
			continue
		}
		tried[id] = true

		sem <- struct{}{} // if it there are already 8 goroutines spinning then this would block

		oWG.Add(1)

		go func() {
			defer oWG.Done()
			defer func() { <-sem }() // popout to make space for next goroutine after execution

			var u *keycloak.User
			var guErr error // GetUser call's error

			var lrError error // ListEffectiveRealmRoles's error
			var roles []string

			wg.Add(2)

			go func() {
				defer wg.Done()
				u, guErr = dir.GetUser(ctx, id)
			}()

			go func() {
				defer wg.Done()
				roles, lrError = dir.ListEffectiveRealmRoles(ctx, id)
			}()

			wg.Wait()

			if guErr != nil || u == nil || lrError != nil {
				return
			}

			if roles == nil {
				roles = []string{}
			}

			mu.Lock()
			out[id] = Facts{Roles: roles, Enabled: u.Enabled}
			mu.Unlock()

		}()
	}

	oWG.Wait()

	return out
}
```

The rest of this lesson walks through it piece by piece.

## 4. The semaphore: limiting users in flight

```go
max2NCallsAgainstKeycloak := 8

sem := make(chan struct{}, max2NCallsAgainstKeycloak)
```

`sem` is a buffered channel with 8 slots, used as a **semaphore** (see [Buffered Channels and Semaphores](../module-2-intermediate/buffered-channels-semaphores)). Each occupied slot is one user currently being looked up.

**Taking a slot, in the loop:**

```go
sem <- struct{}{} // if it there are already 8 goroutines spinning then this would block
```

- While fewer than 8 slots are taken, the send goes through at once and the loop starts the user's goroutine.
- When all 8 are taken, the send **blocks**, so the **loop itself pauses**. No new goroutine is started until a running one gives its slot back.
- Because the slot is taken *before* `go func()`, there are never more than 8 user goroutines alive at once.

**Giving the slot back, in the goroutine:**

```go
defer func() { <-sem }() // popout to make space for next goroutine after execution
```

- Receiving from `sem` empties one slot, which unblocks the loop if it was waiting.
- It's deferred, so the slot comes back however the goroutine ends, including the early `return` for a user Keycloak can't resolve.

**What the 8 means in calls:** each user goroutine makes 2 calls at once, so at most 8 × 2 = **16 requests** are in flight to Keycloak for one `Lookup`. That's the "8*2= 16" in the comment above the constant.

The value carried is `struct{}{}`, which takes zero bytes. The channel only counts slots and never carries data.

## 5. The inner WaitGroup: one user's two calls

```go
var wg sync.WaitGroup
```

Declared **inside** the loop, so each user gets its own. Inside that user's goroutine:

```go
wg.Add(2)

go func() {
	defer wg.Done()
	u, guErr = dir.GetUser(ctx, id)
}()

go func() {
	defer wg.Done()
	roles, lrError = dir.ListEffectiveRealmRoles(ctx, id)
}()

wg.Wait()
```

- **`Add(2)`:** two calls to wait for.
- **The two goroutines:** both requests are sent to Keycloak at the same time. Each writes its own variables (`u, guErr` or `roles, lrError`) and calls `Done` when finished.
- **`Wait()`:** pauses this user's goroutine until both calls are done. Only then are `u`, `roles` and the two errors read, so the result is never read half-written.

The user then takes as long as its **slower** call, not the sum of both.

## 6. The outer WaitGroup: every user

```go
var oWG sync.WaitGroup // outer waitgroup
```

Declared **once, before** the loop. For every user, `oWG.Add(1)` happens in the loop just before `go func()`, and the goroutine ends with `defer oWG.Done()`.

After the loop:

```go
oWG.Wait()

return out
```

The loop only *starts* user goroutines; some are still running when it ends. `oWG.Wait()` holds `Lookup` until **all** of them have finished, so `out` is complete when it's returned. The inner WaitGroups can't do this: each one knows only about its own user's two calls.

## 7. The mutex: why it's needed

```go
var mu sync.Mutex
```

and, inside each user goroutine:

```go
mu.Lock()
out[id] = Facts{Roles: roles, Enabled: u.Enabled}
mu.Unlock()
```

`out` is a single map shared by all user goroutines, and up to 8 of them can finish and write to it at the same moment.

**Go maps aren't safe for concurrent writes.** If two goroutines write a map at the same time, the Go runtime stops the whole program with `fatal error: concurrent map writes`. It isn't a wrong value; it's a crash.

The mutex makes the writes take turns: `Lock()` lets one goroutine in, and any other goroutine calling `Lock()` waits until `Unlock()`. Because there is **one** `mu`, declared next to `oWG` before the loop, every user goroutine uses the same lock, so only one of them writes `out` at a time. The lock is held only for the single map write, so the waiting is tiny compared with the Keycloak calls.

**What doesn't need a lock:**
- **`tried`** is read and written only by the loop itself, never inside a goroutine.
- **`u`, `roles` and the errors** belong to one user's goroutine. The two inner goroutines write them, and they're read only after `wg.Wait()`, which guarantees the writes are finished and visible.

## 8. The whole flow

```text
loop:  user1 → take slot (1/8) → start goroutine
       user2 → take slot (2/8) → start goroutine
       …
       user9 → slots full → loop WAITS ────────────┐
                                                   │
goroutine (user1):  GetUser ─┐                     │
                    roles  ──┴─ wg.Wait() → lock → write out → unlock → give slot back
                                                   │
       user9 → slot free → start goroutine  ◀──────┘
       …
after loop:  oWG.Wait() → every user done → return out
```

## 9. Time saved and load added

N = distinct users on the page, t = time for one Keycloak call.

| | Keycloak calls | Waits in a row | Approximate time |
|---|---|---|---|
| sequential (before) | 2N | 2N | 2N × t |
| this implementation | 2N | ⌈N / 8⌉ | ⌈N / 8⌉ × t |

- The number of calls Keycloak receives doesn't change: still 2 per user. What changes is that the waiting overlaps.
- For a 100-user page, 200 sequential waits become about 13. The best case is up to 16× faster (2 calls overlapped × 8 users). In practice each round waits for its slowest call, so the gain is a little smaller.
- The trade-off is load: one `Lookup` can now have up to 16 requests in flight to Keycloak instead of 1. The semaphore is what keeps that number fixed.

## Exercises

1. Draw the timeline for a page of 20 users: how many rounds, and how many requests are in flight during each?
2. Rewrite `Lookup` with `errgroup.Group` and `SetLimit(8)`. Which lines does it replace? Is `errgroup.WithContext`'s cancel-on-error useful here, given that a failed user is simply left out?
3. Replace the mutex with a slice of results, one slot per user, and build the map after `oWG.Wait()`. Why is no lock needed then?
4. `service.UserService.Profile` (`internal/service/user.go`) makes the same two calls for one user. Make them concurrent. Does it need a semaphore? Why not?

## Check yourself

- What happens on the 9th user while 8 are still running, and what lets it continue?
- Why is the slot taken in the loop rather than inside the goroutine?
- Why does each user need its own inner WaitGroup, while there's only one outer WaitGroup?
- What would happen without the mutex, and why don't `tried`, `u` or `roles` need one?
- Why does Keycloak receive the same number of calls even though the request finishes faster?

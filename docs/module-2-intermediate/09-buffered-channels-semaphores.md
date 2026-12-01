---
title: Buffered Channels and Semaphores
sidebar_label: Buffered Channels & Semaphores
description: How a buffered channel blocks and unblocks, and how one becomes a semaphore that limits how many goroutines run at once.
---

# Buffered Channels and Semaphores

## Learning objectives

- Explain exactly when a send or a receive on a buffered channel blocks.
- Build a counting semaphore from a buffered channel, and say what each line does.
- Decide where to acquire and release the semaphore, and why the order matters.
- Choose between a channel semaphore, `errgroup.SetLimit`, and `golang.org/x/sync/semaphore`.

## Prerequisites

- [Concurrency](concurrency): goroutines, unbuffered channels, the platform buffer policy

## Time estimate

**2 hours**

## Concepts

### From unbuffered to buffered

An **unbuffered** channel has no storage. A send waits until a receiver takes the value, so the two goroutines meet:

```go
ch := make(chan int) // capacity 0
```

A **buffered** channel has a fixed number of slots, given as the second argument to `make`:

```go
ch := make(chan int, 3) // capacity 3
```

It behaves like a small queue with a fixed size:

| Operation | Blocks when… | Otherwise |
|---|---|---|
| send `ch <- v` | the buffer is **full** (`len(ch) == cap(ch)`) | puts `v` in a free slot and continues at once |
| receive `<-ch` | the buffer is **empty** (`len(ch) == 0`) | takes the oldest value and continues at once |

`len(ch)` is how many values are waiting; `cap(ch)` is the number of slots.

Step by step, with capacity 3:

```text
make(chan int, 3)     [ _ _ _ ]   len 0
ch <- 1               [ 1 _ _ ]   len 1   (no wait)
ch <- 2               [ 1 2 _ ]   len 2   (no wait)
ch <- 3               [ 1 2 3 ]   len 3   (no wait — buffer now full)
ch <- 4               blocks …            until someone receives
<-ch                  [ 2 3 4 ]           receiver gets 1; the waiting send of 4 completes
```

The key property: **a send blocks only when every slot is taken.** That's what makes a buffered channel usable as a limit.

### A semaphore: counting permits with a channel

A **semaphore** is a counter of permits. A goroutine must take a permit before doing some work, and return it afterwards. If no permit is free, it waits. With N permits, at most N goroutines are doing that work at any moment.

A buffered channel of capacity N **is** such a counter: each occupied slot is a permit in use.

```go
sem := make(chan struct{}, 8) // 8 permits

sem <- struct{}{}             // acquire: take a permit (blocks while all 8 are taken)
// … limited work …
<-sem                         // release: give the permit back (frees a slot)
```

How each piece works:

- **`chan struct{}`:** the values carry no information; only the *count* of occupied slots matters. `struct{}` takes zero bytes, so the channel holds nothing but that count.
- **`sem <- struct{}{}` (acquire):** fills one slot. When all 8 are full, the 9th acquire **blocks** until someone releases.
- **`<-sem` (release):** empties one slot, which unblocks one waiting acquire.
- **`cap(sem)`:** the limit, in this case 8.

The platform's buffer policy says buffers should be 0 or 1, and anything larger must be justified in a comment. A semaphore is the standard justified case: the buffer is **not a queue of data** that could hide back-pressure, it's the concurrency limit itself. Say so in the comment next to `make`.

### Limiting goroutines: acquire before `go`

The usual shape is one goroutine per item, at most N at once:

```go
sem := make(chan struct{}, 8)
var wg sync.WaitGroup

for _, item := range items {
    sem <- struct{}{} // acquire in the LOOP — the loop pauses while 8 are running
    wg.Add(1)
    go func() {
        defer wg.Done()
        defer func() { <-sem }() // release when this goroutine finishes, however it exits
        process(item)
    }()
}
wg.Wait()
```

Why the order matters:

- **Acquire in the loop, before `go`:** the loop itself pauses when 8 are in flight, so there are never more than 8 goroutines. If you acquire *inside* the goroutine instead, the loop starts a goroutine for every item immediately and they all queue on the semaphore. The work is still limited, but you have created N goroutines, which matters for large N.
- **Release with `defer`:** the permit comes back even if `process` returns early or panics. A permit that's never returned shrinks the limit by one, forever. Once all permits are lost, the program deadlocks.
- **The semaphore limits; the WaitGroup waits.** The semaphore says "at most 8 at once". It says nothing about when the *last* one finishes, which is why `wg.Wait()` is still needed (see [sync.WaitGroup](waitgroup)).

### Alternatives

| Tool | Use when |
|---|---|
| buffered-channel semaphore (this page) | you want the mechanism explicit, or need it alongside `select` |
| `errgroup.Group` + `g.SetLimit(n)` ([golang.org/x/sync/errgroup](https://pkg.go.dev/golang.org/x/sync/errgroup)) | you also want the first error returned and the rest cancelled |
| `semaphore.Weighted` ([golang.org/x/sync/semaphore](https://pkg.go.dev/golang.org/x/sync/semaphore)) | work items cost different amounts, or acquiring must respect a `context` |

All three limit concurrency the same way. They differ in what they do on errors and cancellation.

:::info[Platform connection]
dx-user-go uses exactly this pattern to look up request owners in Keycloak, 8 users at a time. See the [concurrent Keycloak lookups case study](../module-4-platform/concurrent-keycloak-lookups).
:::

## Exercises

1. With `ch := make(chan int, 2)`, write the sequence of sends and receives that makes the third send block, then unblock it. Print `len(ch)` and `cap(ch)` after each step.
2. Write a program that starts 50 goroutines, each sleeping 100 ms, limited to 5 at a time with a channel semaphore. Measure the total time and explain the number.
3. Move the acquire from the loop into the goroutine. Count the goroutines with `runtime.NumGoroutine()` right after the loop in both versions.
4. Remove the `defer` from the release and make `process` return early on an error for some items. What happens to throughput, and when does it deadlock?
5. Rewrite exercise 2 with `errgroup.SetLimit`. Which lines disappear?

## Check yourself

- When does a send on `make(chan T, 3)` block? When does a receive?
- Why is the element type of a semaphore channel `struct{}`?
- What breaks if the release is not deferred?
- What does the semaphore *not* tell you, and what do you use for that?
- Why is a semaphore an acceptable exception to the "buffer 0 or 1" policy?

## References

- [The Go Programming Language Specification: Channel types](https://go.dev/ref/spec#Channel_types)
- [Effective Go: Channels](https://go.dev/doc/effective_go#channels) — includes the buffered-channel semaphore pattern
- [golang.org/x/sync/semaphore](https://pkg.go.dev/golang.org/x/sync/semaphore)
- [golang.org/x/sync/errgroup](https://pkg.go.dev/golang.org/x/sync/errgroup)

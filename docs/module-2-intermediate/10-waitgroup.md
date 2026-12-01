---
title: sync.WaitGroup
sidebar_label: sync.WaitGroup
description: Waiting for a group of goroutines to finish — Add, Done, Wait, the rules that keep it correct, and nesting WaitGroups.
---

# sync.WaitGroup

## Learning objectives

- Explain the counter behind `sync.WaitGroup` and what `Add`, `Done` and `Wait` do to it.
- Follow the three rules: `Add` before `go`, `Done` with `defer`, never copy a WaitGroup after use.
- Use two WaitGroups at two levels when goroutines start goroutines.
- Use `WaitGroup.Go` (Go 1.25+), and know when to reach for `errgroup` instead.

## Prerequisites

- [Concurrency](concurrency)

## Time estimate

**1.5 hours**

## Concepts

### The problem it solves

A `go` statement starts a goroutine and returns **immediately**. Nothing in the language waits for that goroutine to finish:

```go
for _, url := range urls {
    go fetch(url)
}
return // returns at once — the fetches may not have started, let alone finished
```

You need a way to say "wait until all of these are done". That's `sync.WaitGroup`.

### How it works: a counter

A WaitGroup holds a counter:

| Call | Effect on the counter |
|---|---|
| `wg.Add(n)` | counter += n: "n more goroutines to wait for" |
| `wg.Done()` | counter -= 1: "one has finished" (the same as `wg.Add(-1)`) |
| `wg.Wait()` | blocks until the counter is **0** |

```go
var wg sync.WaitGroup

for _, url := range urls {
    wg.Add(1)
    go func() {
        defer wg.Done()
        fetch(url)
    }()
}
wg.Wait() // returns only when every fetch has called Done
```

Timeline with three URLs:

```text
Add(1) Add(1) Add(1)   counter 3      Wait() blocks
fetch #2 → Done()      counter 2
fetch #1 → Done()      counter 1
fetch #3 → Done()      counter 0      Wait() returns
```

### The three rules

1. **Call `Add` before the `go` statement, not inside the goroutine.** Otherwise `Wait` can run before the goroutine has called `Add`, see a counter of 0, and return too early.
2. **Call `Done` with `defer`.** It then runs however the goroutine exits: normal return, early return, or panic. A missed `Done` leaves the counter above 0, so `Wait` blocks forever.
3. **Use it as a value, and don't copy it after first use.** The zero value `var wg sync.WaitGroup` is ready to use, and nothing needs creating. If you pass it to a function, pass a pointer (`*sync.WaitGroup`) to the *same* WaitGroup; a copy has its own counter. `go vet`'s `copylocks` check reports accidental copies.

The counter going **below zero** (more `Done` than `Add`) panics.

### Goroutines that start goroutines: one WaitGroup per level

When each goroutine itself starts goroutines, every level needs its own WaitGroup, and each one waits only for **its own** children:

```go
var outer sync.WaitGroup // waits for one goroutine per item

for _, item := range items {
    outer.Add(1)
    go func() {
        defer outer.Done()

        var inner sync.WaitGroup // waits for THIS item's two calls
        var a, b Result
        inner.Add(2)
        go func() { defer inner.Done(); a = callA(item) }()
        go func() { defer inner.Done(); b = callB(item) }()
        inner.Wait() // both calls finished: safe to read a and b

        use(a, b)
    }()
}
outer.Wait() // every item finished
```

- **The inner WaitGroup is declared inside the loop,** so each item gets a fresh one. It makes the item's goroutine wait before reading `a` and `b`, which the two calls write.
- **The outer WaitGroup** makes the function wait for every item before it returns.
- **`outer.Wait()` can't do `inner`'s job.** It doesn't know about the inner goroutines; it only counts the item goroutines.

`Wait` guarantees that everything the goroutines wrote **before** calling `Done` is visible after `Wait` returns. That's why reading `a` and `b` after `inner.Wait()` is safe without a lock.

### `WaitGroup.Go` (Go 1.25+)

Since Go 1.25, `wg.Go(f)` does the `Add(1)`, the `go`, and the `defer Done()` in one call:

```go
var wg sync.WaitGroup
wg.Go(func() { a = callA(item) })
wg.Go(func() { b = callB(item) })
wg.Wait()
```

It behaves the same as the explicit form, but you can't forget a `Done` or put the `Add` in the wrong place.

### WaitGroup or errgroup?

`sync.WaitGroup` only waits. [`errgroup.Group`](https://pkg.go.dev/golang.org/x/sync/errgroup) waits **and**:
- returns the first error any goroutine returned;
- with `errgroup.WithContext`, cancels the others once one fails;
- with `SetLimit`, limits how many run at once.

Use a WaitGroup when the goroutines don't return errors, or handle them themselves. Use errgroup when one failure should fail the whole group.

:::info[Platform connection]
dx-user-go's concurrent Keycloak lookups use exactly the two-level shape above, plus a semaphore to limit the outer level. See the [concurrent Keycloak lookups case study](../module-4-platform/concurrent-keycloak-lookups).
:::

## Exercises

1. Start 10 goroutines that each append to a shared slice under a mutex, and wait with a WaitGroup. Then move `wg.Add(1)` inside the goroutine and run it many times. What do you sometimes see, and why?
2. Remove `defer` from `Done` and make the goroutine return early. What happens to `Wait`?
3. Pass a WaitGroup to a helper **by value**. Run `go vet` and explain the warning.
4. Build the two-level example with fake `callA`/`callB` that sleep 100 ms. Time it for 5 items with and without the inner goroutines.
5. Rewrite exercise 4 with `wg.Go`.

## Check yourself

- What does the counter mean at any moment?
- Why must `Add` happen before `go`?
- Why does each item need its own inner WaitGroup, instead of one shared inner WaitGroup?
- After `Wait` returns, why is it safe to read values the goroutines wrote?
- When would you choose errgroup instead?

## References

- [sync.WaitGroup](https://pkg.go.dev/sync#WaitGroup), including `WaitGroup.Go`
- [The Go Memory Model](https://go.dev/ref/mem): what `Wait` guarantees about visibility
- [golang.org/x/sync/errgroup](https://pkg.go.dev/golang.org/x/sync/errgroup)

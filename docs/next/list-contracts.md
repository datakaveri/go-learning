---
title: Changing the parser, keeping the contract (dev-next)
sidebar_label: Keeping a list contract
description: "How dx-user-go's list endpoints moved to a new query parser without breaking a single client: parameter aliases, names accepted but ignored, filters the service decides, stable sort orders, and parity tests against a real database."
---

# Changing the parser, keeping the contract

**Status: In development** on dx-common-go's and dx-user-go's `dev-next` branches ([what is dev-next?](index.md)).
Nothing in this lesson changes how a service on `dev` is written.

A **list endpoint** answers a request such as `GET /delegations?status=active&sort=createdAt:desc&page=2` with one
page of rows. The query string is part of the endpoint's **contract**: the set of requests that work, and what each
returns. Clients (the web UI, scripts, other services) are written against it.

dx-user-go had two generations of code reading these query strings: a **legacy parser** (`request.From`) and the
**platform** one (`platform/filter`, `platform/paging` and `dxsql.ListSchema`). The legacy one is deleted in a later
phase, so every endpoint had to move. The two parsers do not accept exactly the same requests, and a move that
ignores that breaks clients quietly: nothing fails to compile, a request that worked yesterday is a 400 today.

This lesson shows the tools used to move them without breaking anyone. The reference page is
[Moving a list endpoint without breaking its clients](https://datakaveri.github.io/dx-common-go-docs/next/list-endpoints).

## 1. Find out what the contract really is

Start by listing what each parser accepts, not what the documentation says. Reading the legacy parser showed:

- it names the end of a time range `endtime`; the platform parser names it `endTime`;
- it accepts `search_term`, `cursor`, `time`, `endtime` and `timerel` on **every** endpoint, even where nothing
  reads them;
- it treats `page=abc` as page 1, where the platform parser answers 400.

The first two are requests real clients send (the web UI sends `endtime`), so they must keep working. The third is a
request that was already wrong; answering 400 to it is acceptable. Deciding which differences are which is a
product decision, and it was the owner's (option B, 2026-12-14), not the programmer's.

This step found a live bug: endpoints moved earlier, without this check, had been answering 400 to the UI's
`endtime` for five days.

## 2. An alias: two names, one parameter

The fix for a renamed parameter is an **alias**: the old name is read as if it were the new one.

```go
spec := filter.MustNew(fields, filter.DefaultTime("createdAt", keyCreatedWindow)).
    Alias("endtime", "endTime")
```

Two design choices are worth copying:

- **Both names in one request is an error**, not "the new one wins". If a client sends both and they differ, one
  of them is a mistake; choosing silently would hide it.
- **A mistake in the alias itself panics** (an alias for a name the spec does not parse, or for a name it already
  accepts). The spec is built once, when the service starts, so the service fails before serving a single request.
  A panic at start-up is cheap; a wrong contract in production is not.

`Alias` returns a new `Spec` instead of changing the one it is called on. The spec is a package-level value shared
by every request, so changing it in place would be a data race waiting to happen. Look at how it copies its map
before writing to it:

```go
func (s Spec) clone() Spec {
    out := s // copies the struct, but out.aliases still points to the same map
    out.aliases = make(map[string]string, len(s.aliases)+1)
    for k, v := range s.aliases {
        out.aliases[k] = v
    }
    // …
    return out
}
```

Copying a struct in Go does **not** copy the maps or slices inside it; both copies share them. Any method that
returns a modified copy of a struct holding a map has to copy the map too.

## 3. Names that are accepted but do nothing

`Allow("search_term")` makes the spec accept a name **without parsing it**. Every other unknown name is still a 400,
so typos are still caught. An allowed name is never a filter, so it cannot change which rows come back.

## 4. Filters the service decides

"My delegations" must list the caller's delegations, whatever `delegatorId` the query names. The service removes
the client's filter and adds its own:

```go
filters := q.Filters.Without(KeyDelegatorID)
// … compile the remaining filters, then:
preds = append(preds, dxsql.Eq("delegator_id", callerID))
```

`Without` returns a copy too, for the same reason as `Alias`: the parsed request belongs to the caller, who may
still use it.

## 5. Rows that tie, and why a page can repeat a row

Sorting by `status` leaves rows with the same status in whatever order the database likes, and the database may
choose differently for each query. With pages read by `LIMIT 10 OFFSET 10`, page 2 is computed by a separate query
from page 1, so a row can land on both pages and another on neither.

The fix is a **tie-break**: a unique column added at the end of every sort, such as `ORDER BY status, id`. Now every
row has exactly one position. The legacy parser sorted the tie-break in the direction of the last sort key; where an
endpoint had that, the move kept it, because clients see the order. Where an endpoint had no tie-break, adding one
changes nothing anyone could have relied on.

## 6. Prove it: parity against a real database

A **parity test** runs the old and the new code on the same input and requires the same output. Here the input is a
query string and the output is a page of rows, so the test needs a database:

```go
for _, raw := range []string{
    "", "page=2&size=3", "status=active", "status=ACTIVE",
    "sort=status:asc;createdAt:asc",
    "time=2026-10-02T00:00:00Z&endtime=2026-10-09T23:00:00Z&timerel=between",
    // … 20 to 30 cases: every filter, every time parameter, every sort key, pages
} {
    lreq, err := legacyListRequest(raw, "delegator_id", alice) // the old parser, copied into the test
    if err != nil {
        t.Fatalf("%q: legacy parser refused: %v", raw, err)
    }
    wantIDs, wantTotal, err := legacyList(ctx, db, lreq) // the old SQL, copied too
    // …
    page, err := svc.ListAsDelegator(ctx, alice, parseQuery(t, ListSpec(), raw)) // the new code
    // …
    if !slices.Equal(ids(page.Items), wantIDs) || page.Info.TotalCount != wantTotal {
        t.Errorf("%q:\n legacy %d %v\n    now %d %v", raw, wantTotal, wantIDs, page.Info.TotalCount, ids(page.Items))
    }
}
```

What makes such a test trustworthy:

- **Copy the old code into the test file** as it was before the move. The test keeps comparing against the old
  behaviour even after the production code no longer contains it.
- **Seed data with both distinct and repeated values.** Distinct values make every order checkable; repeated ones
  exercise ties.
- **Count the comparisons that returned rows.** Two empty pages are always equal. The delegation test requires that
  at least half of its 120 comparisons select something (99 do).
- **Test the edges of the contract too:** every name the old parser accepted is still accepted, and every request it
  refused is still refused.
- **Break the new code on purpose** and check that the test fails: flip `>` to `<` in the expiry rule, drop the
  organisation scope. If the test still passes, it is not testing what you think. Restore the file from a copy you
  made first, not from version control, so no other unfinished change is lost.

## Check yourself

1. A request carries `endtime=…` and `endTime=…` with the same value. Why is it still refused?
2. `type Spec struct{ aliases map[string]string }`. A method does `out := s; out.aliases["a"] = "b"; return out`.
   What goes wrong, and when would you notice?
3. A listing sorts by `created_at`, which is unique in your test data. Do you need a tie-break, and does the
   parity test tell you?
4. Your parity test passes 30 of 30 cases. What two checks would you add before trusting it?

<details>
<summary>Answers</summary>

1. The parser does not compare the values: refusing both names is simpler and catches the case where they differ.
   A client sends one name, so no real client is affected.
2. `out` shares the map with `s`, so the write changes the original spec, which every request uses: other
   endpoints, or other requests running at the same time, see the alias. You might only notice under load, or never.
3. In production `created_at` can repeat (two rows in the same millisecond), so yes. The test does not tell you,
   because its data has no ties on that column: add a case with repeated values.
4. That most cases actually return rows (empty matches empty), and that breaking the new code on purpose makes the
   test fail.

</details>

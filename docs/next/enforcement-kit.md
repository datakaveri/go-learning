---
title: Lint kit and analyzers (dev-next)
sidebar_label: Lint kit and analyzers
description: "How the next-gen SDK enforces one way to do each thing: a shared golangci-lint configuration with a ratchet, and Go analyzers for rules lint cannot express."
---

# Lint kit and analyzers

**Status: In development** on dx-common-go's `dev-next` branch ([what is dev-next?](index.md)). Services on `dev` keep
their own `.golangci.yml`; dx-user-go's `dev-next` already runs the kit described here.

The SDK has one way to log, one way to talk to Postgres, one way to serve HTTP. This lesson is about how that is
checked rather than hoped for: what a service runs in CI, how to live with code that does not meet the rules yet,
and how a rule that needs the code's types is written as a Go analyzer. The reference is
[Enforcement kit](https://datakaveri.github.io/dx-common-go-docs/next/enforcement-kit) in dx-common-go-docs.

:::tip[Want a hands-on walkthrough first?]
Try [Hands-On: The DX Enforcement Kit in Action](dx-datasets/07-enforcement-kit-hands-on.md) for the complete
allowed-vs-forbidden cheat sheet and a step-by-step lab where you deliberately break rules and watch `golangci-lint`,
`dx vet`, and `dx lint config -check` catch every mistake.
:::

## Two kinds of rule

Some rules are about **names**: "no file imports `github.com/jackc/pgx`", "nobody calls `os.Getenv`". A linter
answers these by looking at import lines and identifiers. golangci-lint's `depguard` (imports) and `forbidigo`
(identifiers) do it, configured in YAML.

Other rules are about **meaning**: "this string is a SQL query that pages by hand", "this call starts an HTTP
server". An import line cannot tell you that; you need to know what a string contains and which type a method
belongs to. These are written as **analyzers** with Go's analysis framework, `golang.org/x/tools/go/analysis`,
which is what `go vet` itself is built from. The SDK ships its analyzers as one command, `dxvet`.

## The lint kit

Every service runs the same golangci-lint configuration, and it comes from the SDK:

```bash
go run github.com/datakaveri/dx-common-go/cmd/dx lint config          # write .golangci.yml
go run github.com/datakaveri/dx-common-go/cmd/dx lint config -check   # CI: fail if it differs
```

`go run` builds `cmd/dx` from the SDK version your `go.mod` resolves, and that binary carries the configuration
embedded with `//go:embed`. So the rules you get are the rules of the SDK you build against. When you upgrade the
SDK, you re-run `dx lint config` and get the new rules.

A `depguard` rule in the kit looks like this:

```yaml
one-way-to-sql:
  files:
    - "$all"
  deny:
    - pkg: github.com/jackc/pgx
      desc: "use platform/database/sql (DB, Tx, Repo[T]); for driver-specific work import platform/database/sql/pgx"
```

The `desc` is what the developer reads when the build fails, so it names the replacement, not just the ban.

### The ratchet

A rule switched on across an existing codebase finds old code that breaks it. You cannot fix all of it in one
change, and you do not want to turn the rule off. A **ratchet** is the list of known exceptions, one file and one
rule per entry, each with its reason, kept so that it only ever gets shorter:

```yaml
# BEGIN dx-lint-ratchet
# Mints the service's user tokens (ES256); the SDK has a verifier and a
# workload issuer but no user-token issuer yet (Phase 4).
- path: internal/token/issuer\.go
  linters: [depguard]
  text: github.com/golang-jwt/jwt
# END dx-lint-ratchet
```

New code meets the rule from day one, because a new file is never on the list. Old code leaves the list as it is
migrated. The block is the only part of `.golangci.yml` a service edits; `dx lint config` rewrites everything else.

## Writing an analyzer

An analyzer is a value of type `*analysis.Analyzer`: a name, a doc string, and a `Run` function that receives one
package at a time as an `*analysis.Pass`. The pass holds the parsed files (`pass.Files`), the type information
(`pass.TypesInfo`) and a way to report (`pass.Report`).

### Matching by type, not by name: ownserver

`ownserver` reports a service starting its own server, because `bootstrap.Run` does that, with readiness, draining
and an ordered shutdown. The naive check, "a call whose name is `ListenAndServe`", would also flag any type of yours
that has a method with that name. The analyzer asks the type checker which function is really called:

```go
ins.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
    call, ok := n.(*ast.CallExpr)
    if !ok {
        return
    }
    // ...
    fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
    if !ok {
        return
    }
    name := fn.FullName() // "(*net/http.Server).ListenAndServe"
    advice, ok := banned[name]
    // ...
})
```

`typeutil.Callee` resolves the call to the function or method it invokes, and `FullName` spells it with the
package path and receiver type. A local `fake{}.ListenAndServe()` has a different full name and is not reported.
`ins` is an `inspector.Inspector`, the shared index over the syntax trees that the `inspect` analyzer provides;
`Preorder` visits only the node types you list, which is faster than walking every node yourself.

### Matching what a string says: sqlpaging

`sqlpaging` reports SQL paging written by hand (`LIMIT $2 OFFSET $3` in a Go string) because `dxsql`'s
`Query.Paged(ctx, paging.Request)` does it in one way for every service. It visits string literals, unquotes them,
and tests them with regular expressions. The care is in the misses: `LIMIT 1` is not paging, and
`fmt.Errorf("over the limit %d")` is prose, so the keyword must be upper case or the literal must contain `SELECT`.
A literal that ends in `LIMIT ` only counts when a value is concatenated after it (`" LIMIT " + strconv.Itoa(n)`),
which the analyzer finds by looking at the left operand of each `+`.

### Exceptions that cannot rot

An analyzer needs an escape hatch for known exceptions, and it should not become a place where exceptions
accumulate. `dxvet` reads directives like this:

```go
//dxvet:allow sqlpaging rows are read as to_jsonb, a shape dxsql Query does not scan; Phase 5
stmt := fmt.Sprintf(`SELECT to_jsonb(t) FROM asset_request t%s%s LIMIT $%d OFFSET $%d`, where, order, n+1, n+2)
```

Two rules keep them honest: a directive without a reason is a finding, and a directive that suppresses nothing is a
finding. When someone fixes the query, the directive has to go in the same change. That is the ratchet again, in
code.

### Testing an analyzer

`golang.org/x/tools/go/analysis/analysistest` runs an analyzer over small packages under `testdata/src/` and
compares its findings with `// want` comments on the same lines:

```go
func reported(h http.Handler) {
    _ = http.ListenAndServe(":8080", h) // want `own server \(http.ListenAndServe\)`
}

func notReported() { _ = fake{}.ListenAndServe() } // no want: must not be reported
```

A finding with no matching `want`, or a `want` with no finding, fails the test. Write the misses as carefully as the
hits: they are what stops an analyzer from being switched off for crying wolf.

## Why dxvet is not a Go tool in your go.mod

Go 1.24 added `tool` directives (`go get -tool …`), which would make `go tool dxvet` work. They were tried and
rejected: tools share the module's dependency graph, and adding the analysis toolchain raised dx-user-go's
production `x/crypto`, `x/net` and `x/sys` versions. A linter must not change what goes into your binary. So the
analyzers live in their own module (`dx-common-go/vet`), and `dx vet ./...` builds them from the SDK checkout your
module already points at.

## In CI

```yaml
- name: Lint kit up to date
  run: go run github.com/datakaveri/dx-common-go/cmd/dx lint config -check
- name: dxvet
  run: go run github.com/datakaveri/dx-common-go/cmd/dx vet ./...
```

next to the usual `golangci-lint run ./...` (v2.15 or later).

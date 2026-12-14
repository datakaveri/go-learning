---
title: Keeping a library out of your callers' code (dev-next)
sidebar_label: Keeping a library inside
description: "How dx-common-go's OpenAPI home keeps the checking library inside the SDK: translate its errors into a type of your own, depend on a small interface instead of the package, and prove with a parity test that nothing a client sees changed."
---

# Keeping a library out of your callers' code

**Status: In development** on dx-common-go's and dx-user-go's `dev-next` branches ([what is dev-next?](index.md)).
Nothing in this lesson changes how a service on `dev` is written.

One of the SDK's goals is that **services do not know which libraries are inside it**. If a service never names a
library, the SDK can upgrade or replace that library and no service has to change. This lesson shows how that goal was
met for one case: checking HTTP requests against an OpenAPI document. The reference page is
[OpenAPI documents and request checks](https://datakaveri.github.io/dx-common-go-docs/next/openapi).

Two terms first:

- An **OpenAPI document** describes an HTTP API: its paths, parameters and body shapes. The SDK uses it to refuse a
  request that does not match, with a 400, before any handler runs.
- A **leak** is when a library's types appear where a caller can see them (a parameter, a return value, an error a
  caller is expected to inspect). Once a caller uses them, the library is part of the caller's code too.

## 1. Find the leak

The checking is done by an open-source library, kin-openapi. The legacy SDK package let a service word the 400 itself
through a hook, `ValidationDetail func(error) string`. The hook received the library's error. To learn *what* was
wrong, the service had to unwrap it into the library's types. This is dx-user-go's code before the change
(`internal/javavalid/detail.go`):

```go
import (
    stderrors "errors"
    "fmt"

    "github.com/getkin/kin-openapi/openapi3filter"
)

// Detail is the 400 detail for a kin-openapi request-validation error, empty
// for anything that is not one (the platform's generic text then stays).
func Detail(err error) string {
    var re *openapi3filter.RequestError
    if !stderrors.As(err, &re) {
        return ""
    }
    switch {
    case re.Parameter != nil:
        return parameterMessage(re)
    case re.RequestBody != nil:
        return bodyMessage(re)
    }
    return ""
}
```

The hook's signature says `error`, which looks neutral. But the only way to use it is to know which library made the
error. The type in the signature is not the whole contract: **what the caller must do with a value is part of the
API too.**

## 2. Translate at the edge: a type of your own

The fix is to describe the failure in the SDK's own words, and to do the translation once, inside the SDK. The new
package `platform/http/openapi` defines a `Failure` that holds only what a caller needs:

```go
// Failure describes why a request does not match the document.
type Failure struct {
    In          string // "query", "path", "header", "cookie" or "body"
    Name        string // the parameter's name; empty for the body
    Type        string // the parameter's declared type ("integer", …)
    Kind        Kind   // KindMissing, KindEmpty, KindMalformed, KindInvalid, …
    Value       string // the raw text, for KindMalformed only
    ContentType string
    Line, Column int
    EndOfInput   bool
    Rule        Rule   // for KindInvalid: keyword, path, limits
}
```

(Shortened: the real type has a comment on every field.) A function inside the SDK, `failureOf`, is the only code that
reads the library's error types. The hook becomes `Detail func(Failure) string`, and dx-user-go's code now reads:

```go
import (
    "fmt"

    "github.com/datakaveri/dx-common-go/platform/http/openapi"
)

// Detail is the 400 detail for a request-validation failure, empty for one
// it has no wording for (the platform's generic text then stays).
func Detail(f openapi.Failure) string {
    switch {
    case f.In == "body":
        return bodyMessage(f)
    case f.Name != "":
        return parameterMessage(f)
    }
    return ""
}
```

The kin-openapi import is gone from the service. Two side benefits came with the new type:

- **It decides what is safe to pass on.** A request body may contain a password. `Failure` carries no value from a
  body; the only request text in it is a parameter that could not be read as its type (`?page=abc`). With the raw
  library error, every caller had to remember not to print it.
- **It can fix the library's quirks once.** The library reports a forbidden extra property under the keyword
  `properties`; `Failure` reports it as `additionalProperties`, the JSON Schema keyword that actually forbids it.
  dx-user-go could now word that case as the Java service did, which it never could before.

## 3. Depend on a small interface, not on the package

The router in `platform/http` must run the check. If `platform/http` imported `platform/http/openapi`, every service
that uses the router would build the OpenAPI library in, even a service without a document. So the router declares
only what it needs:

```go
// OpenAPI is what RouterSpec.OpenAPI takes: an OpenAPI document with what to
// do with it. platform/http/openapi provides one (Document.Mount); the router
// does not depend on it, so a service without a document does not build the
// OpenAPI library in.
type OpenAPI interface {
    // Docs serves the document, at paths relative to where it is mounted.
    Docs() http.Handler
    // Validator checks requests (and, if configured, responses); a refusal
    // is written with fail.
    Validator(fail func(http.ResponseWriter, *http.Request, error)) func(http.Handler) http.Handler
}
```

In Go a type satisfies an interface just by having its methods; it never names the interface. So the arrow of the
import runs one way only: `platform/http/openapi` knows about the router, the router does not know about it. A service
connects the two in one line:

```go
OpenAPI: doc.Mount(openapi.FromConfig(cfg.OpenAPI)),
```

The `fail` parameter matters too. The router passes its own error writer, so a refused request is answered in the same
shape as every other error of that service, and the check needs to know nothing about that shape.

## 4. Prove that nothing a client sees changed

A client does not care which library checks its request; it cares about the status and the bytes it gets back. The
test `openapi/parity_test.go` sends the same set of requests through the legacy middleware and the new home, inside
the same router, in four set-ups (the platform's error shape, a service's own error writer, response checks on, a
service wording hook), and requires the same status, `Content-Type` and body bytes.

Where that test lives is a choice too. It imports the legacy package, which will be deleted, so it sits in the legacy
tree (`openapi/`), not in `platform/`. The rule "no `platform/` package imports a legacy one" then holds for tests as
well, and the test is deleted together with the code it compares against.

In dx-user-go, the existing tests already pinned every Java-worded 400, so moving `javavalid` to `Failure` was checked
by running them unchanged.

## Check yourself

1. A function's signature is `func(err error) string`. Can it still leak a library? How would you tell?
2. Why does `Failure` carry the raw text of a malformed parameter, but never anything from the body?
3. `platform/http` declares the `OpenAPI` interface instead of importing `platform/http/openapi`. What would a
   service without an OpenAPI document pay if it imported the package instead?
4. The parity test passes. Name one way the new home could still differ from the legacy one that the test cannot
   see.

<details>
<summary>Answers</summary>

1. Yes. If the only useful thing a caller can do with `err` is unwrap it into a library's type, the library is part
   of the contract. Look at what callers do with the value, not only at its declared type.
2. The parameter text is needed to word the error ("For input string: "abc"") and is short and visible in the URL
   anyway. A body can hold secrets such as passwords, and an error message ends up in logs and in front of users.
3. The OpenAPI library and its own dependencies would be compiled into its binary and listed in its `go.sum`, though
   it never checks a request.
4. Any request the test's set does not contain: for example a parameter style or a schema keyword no case uses. A
   parity test is only as good as its inputs; add a case when you find a new kind of request.

</details>

---
title: Keycloak HTTP Client Configuration
sidebar_label: Keycloak HTTP Client
description: How dx-user-go configures the HTTP client it uses for Keycloak — connection pooling, connection limits, and two different timeouts.
---

# Keycloak HTTP client configuration

**Status: Implemented.** Merged into dx-user-go `dev`: [PR #28](https://github.com/datakaveri/dx-user-go/pull/28), merge commit `68e95bd`, source in [`internal/keycloak`](https://github.com/datakaveri/dx-user-go/tree/dev/internal/keycloak). Not yet released to `main` or deployed.

Every Keycloak call in dx-user-go goes through one HTTP client, built in `internal/keycloak/admin.go` → `New`. The [concurrent Keycloak lookups](concurrent-keycloak-lookups) case study sends up to 16 of those calls at once from a single page load, so the client's **connection pool** matters. This lesson explains how it's configured and why.

## Learning goals

After this lesson you can:

- explain what an `http.Transport` connection pool does, and what each setting here controls;
- tell `http.Client.Timeout` and `Transport.IdleConnTimeout` apart;
- explain how `IdleConnTimeout` relates to the server's own idle timeout, and how that was measured;
- say when the pool settings matter (HTTP/1.1) and when they matter less (HTTP/2).

## The code

As committed in `7e20494`:

```go
// New builds a Keycloak admin client.
func New(cfg config.KeycloakConfig) *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 32           // how many open conns to keep in pool for reuse (saves a handshake)
	tr.MaxConnsPerHost = 64               // hard ceiling of opened connections with keycloak
	tr.IdleConnTimeout = 60 * time.Second // how long to keep idle conns in pool for reuse

	return &Client{cfg: cfg, http: &http.Client{Timeout: 10 * time.Second, Transport: tr}}
}
```

## Connection pooling, in brief

Opening a connection to Keycloak costs a TCP handshake plus, over HTTPS, a TLS handshake: several network round trips before any request is sent. So Go's HTTP client doesn't throw a connection away after a request. It parks it in a **pool**, and the next request to the same host reuses it.

The pool belongs to the **`http.Transport`**, and the `http.Client` uses a transport to send requests. So the pool settings live on `tr`, the transport, while the per-request timeout lives on the client.

## Starting from the default transport

```go
tr := http.DefaultTransport.(*http.Transport).Clone()
```

`http.DefaultTransport` is the transport Go uses when you don't specify one. `.Clone()` copies it, so this client keeps all of Go's sensible defaults (proxy settings from the environment, connect and TLS-handshake timeouts, HTTP/2 support) and changes only the three settings below. Changing the clone doesn't affect any other HTTP client in the process.

## The three settings

```go
tr.MaxIdleConnsPerHost = 32           // how many open conns to keep in pool for reuse (saves a handshake)
tr.MaxConnsPerHost = 64               // hard ceiling of opened connections with keycloak
tr.IdleConnTimeout = 60 * time.Second // how long to keep idle conns in pool for reuse
```

| Setting | Go default | Here | What it controls |
|---|---|---|---|
| `MaxIdleConnsPerHost` | 2 | 32 | How many **unused** connections to Keycloak are kept in the pool for reuse. Beyond this, a connection is closed when its request finishes. |
| `MaxConnsPerHost` | 0 (no limit) | 64 | The **total** number of connections to Keycloak at once: in use plus idle. When reached, a new request waits for a connection to free up. |
| `IdleConnTimeout` | 90 s | 60 s | How long an unused connection may sit in the pool before the transport closes it. |

### `MaxIdleConnsPerHost`: room in the pool

With the default of 2, if 16 requests run at the same time, only 2 connections stay in the pool afterwards and the other 14 are closed. The next burst then has to open 14 new connections, handshakes included. With 32, the connections from a burst are kept and reused by the next one.

### `MaxConnsPerHost`: a ceiling for the whole process

The case study's semaphore limits **one** `Lookup` call to 16 requests. But several admins can load pages at the same time, and each request runs its own `Lookup`. `MaxConnsPerHost` is the limit that covers **all** of them together: however many requests are in progress, dx-user-go holds at most 64 connections to Keycloak at once. That protects Keycloak, and this service's own resources, during a burst.

### `IdleConnTimeout`: how long to keep a spare connection

An idle connection costs a little memory and a socket on both sides, so it isn't kept forever. After 60 s unused, the transport closes it, and the next request opens a fresh one. Why 60 s specifically is explained below.

## Two different timeouts

```go
return &Client{cfg: cfg, http: &http.Client{Timeout: 10 * time.Second, Transport: tr}}
```

| Setting | Limits | When exceeded |
|---|---|---|
| `http.Client.Timeout` (10 s) | **one request**, from start to finish: getting a connection, sending, waiting for Keycloak, reading the whole response | the request fails with an error, e.g. `context deadline exceeded (Client.Timeout exceeded …)` |
| `Transport.IdleConnTimeout` (60 s) | **one unused connection** in the pool | the connection is quietly closed; nobody sees an error, the next request just opens a new connection |

The first protects a dx-user-go request from a slow or hung Keycloak. The second only tidies the pool.

## Why 60 seconds: below the server's limit

Both ends of a connection decide on their own how long an idle connection may live. If **Keycloak's side** gives up first, Go's pool can briefly hold a connection the server has already closed. Go normally notices and opens a new one. But a request written at exactly the moment the server closes can fail, and Go retries automatically only requests that are safe to repeat, such as `GET`. Keycloak admin writes (role grants, user updates) are not retried.

Keeping the client's limit **below** the server's avoids that window. The client always closes first.

### Measuring the server's limit

The dev Keycloak doesn't state its idle timeout: there's no `Keep-Alive` response header and no visible proxy configuration. So it was measured from outside with a small Go program:

1. Make a `GET` to a public, read-only Keycloak URL. This opens a connection and parks it in the pool.
2. Stay idle for W seconds.
3. Make a second `GET`, and check whether it reused the same connection.

Step 3 uses [`net/http/httptrace`](https://pkg.go.dev/net/http/httptrace): its `GotConn` hook reports `GotConnInfo.Reused` for each request. The client's own `IdleConnTimeout` was set to an hour, so a connection that wasn't reused must have been closed by the server. Each W ran in parallel on its own connection, over both HTTP/2 and HTTP/1.1.

| Idle time W | Same connection reused? |
|---|---|
| up to 74 s | yes |
| 75 s and above | no: the server had closed it |

The dev Keycloak closes idle connections at **75 s**, which matches nginx's default `keepalive_timeout`. Go's default `IdleConnTimeout` (90 s) is above that; 60 s sits safely below. Production may sit behind a different proxy and should be measured the same way.

## HTTP/2 or HTTP/1.1: when the pool settings matter

- **HTTP/2:** the dev Keycloak answers over HTTPS with HTTP/2, which sends many requests at the same time over **one** connection. There, the number of pooled connections matters little.
- **HTTP/1.1** (for example a plain `http://keycloak:8080` inside a cluster): each in-flight request needs its own connection. This is where `MaxIdleConnsPerHost` and `MaxConnsPerHost` do most of their work.

`IdleConnTimeout` matters for both: in the measurement, HTTP/2 and HTTP/1.1 connections were closed at the same 75 s.

## Exercises

1. Write the idle-connection probe described above with `httptrace`, and run it against a server you control with a known keep-alive timeout.
2. Using an `httptest.Server`, send 16 concurrent requests with the default transport and with this one. Count new connections using `httptrace`'s `ConnectStart` hook. Explain the difference.
3. Set `MaxConnsPerHost` to 4 and send 16 concurrent requests. What happens to the others while 4 are in progress?
4. Why does changing `tr` not affect other HTTP clients in the same process?

## Check yourself

- Which setting would you change if every burst of requests opened many new connections?
- Which limit protects Keycloak when many dx-user-go requests run at once: the case study's semaphore, or `MaxConnsPerHost`?
- What's the difference between `Client.Timeout` and `IdleConnTimeout`?
- Why should the client's idle timeout be below the server's, and how would you find the server's value?

## References

- [net/http: Transport](https://pkg.go.dev/net/http#Transport): every field, with its default
- [net/http: Client](https://pkg.go.dev/net/http#Client)
- [net/http/httptrace](https://pkg.go.dev/net/http/httptrace)

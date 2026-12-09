---
title: Next-gen SDK (dev-next)
sidebar_label: What is dev-next?
description: The long-running dev-next branch where dx-common-go becomes the one SDK, and how lessons about it are marked.
---

# Next-gen SDK (`dev-next`)

**Status: In development.** Nothing in this section is on `dev` yet.

dx-common-go is becoming the one SDK for DX Go services: one way to do each thing, with the libraries underneath (zap,
chi, pgx, …) hidden behind it so that they can be replaced without touching a service. Because that changes APIs that
every team uses, the work happens on a separate long-running branch, **`dev-next`**, in dx-common-go and in each
service that adopts it. `dev` is merged into `dev-next` regularly, and `dev-next` is merged back into `dev` in one
reviewed step when the fleet is ready.

~~~mermaid
flowchart LR
  F["feature branches<br/>(feat/…)"] -->|pull request| N["dev-next<br/>next-gen SDK + adopting services"]
  D["dev<br/>what every team builds on"] -->|"regular sync"| N
  N -.->|"promotion, once"| D
~~~

Every other lesson on this site teaches `dev`. Lessons in this section teach `dev-next`, and each one says so at the
top. When `dev-next` is promoted, they replace the lessons they update.

| Lesson | Updates |
|---|---|
| [Logging with slog](logging.md) | [Structured logging](../module-2-intermediate/05-logging.md) (zap) |

The design, roadmap and decisions behind `dev-next` are in dx-common-go-docs, under *Next-gen SDK (dev-next)*.

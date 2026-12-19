# Getting started

This page walks you from "I have a fresh Go project" to running code that uses **logger**, **codec**, and **errs**. Five minutes, no toolchain assumptions beyond a working Go install.

## Requirements

- Go **1.27.5 or newer — mandatory**. Every module of the SDK declares `go 1.27.5` and `MODULE.bazel` pins the toolchain to 1.27.5. An older `go` command (1.21 or later) with the default `GOTOOLCHAIN=auto` downloads and runs Go 1.27.5 itself; with `GOTOOLCHAIN=local`, or where it cannot download, it refuses the build — the `go` directive is the requirement, not any single language feature. (The features the SDK does use — `for b.Loop()`, `b.Context()`, range-over-int — landed in 1.22/1.24 and are not what sets the floor.)
- A Go module to import from: `go mod init github.com/<you>/<project>` if you don't have one yet

## Install

Each family of `pkg/v1` is a Go module of its own, `github.com/kitsunium/sdk/pkg/v1/<family>`, built on the shared `…/internal` module; the framework is the root module `github.com/kitsunium/sdk`, and none links anything but the standard library (ADR 0171). Require the families you use, each at its own version; only the packages you import end up in your binary:

```bash
go get github.com/kitsunium/sdk/pkg/v1/data@latest github.com/kitsunium/sdk/pkg/v1/errs@latest github.com/kitsunium/sdk/pkg/v1/observe@latest
```

Writing the imports below first and running `go mod tidy` works as well: Go resolves an import nothing in your go.mod provides to the module with the LONGEST path that provides it, which is the family's. A go.mod on a root between v0.18.0 and v0.19.7 — which held `pkg/` and `internal/` — is lifted past them by the first family it adds, and so is one that still requires `…/pkg` v0.17.0 or older: every family requires `…/pkg` and the three old `…/internal/*` modules at their v0.18.0, which hold no package, so `go get github.com/kitsunium/sdk/pkg/v1/<family>@latest && go mod tidy` is the whole migration (root `README.md`).

## Hello, codec

`codec.Marshal` dispatches over a `Format` registry — text, binary, base-N, all the same call:

```go
package main

import (
    "fmt"

    "github.com/kitsunium/sdk/pkg/v1/data/codec"
)

func main() {
    payload := map[string]any{"hello": "world", "answer": 42}

    // JSON
    out, err := codec.Marshal(codec.JSON, payload)
    if err != nil {
        panic(err)
    }
    fmt.Println(string(out))

    // Switch the wire format with one string — same payload, same call.
    cbor, _ := codec.Marshal(codec.CBOR, payload)
    fmt.Printf("CBOR is %d bytes\n", len(cbor))
}
```

Twenty-four Format names are registered out of the box (`asn1-der`, `bson`, `cbor`, `csv`, `flatbuffers`, `form`, `json`, `msgpack`, `multipart`, `ndjson`, `pem`, `tlv`, `toml`, `xml`, `yaml`, and the nine base-N variants `base16`/`base32`/`base45`/`base58`/`base62`/`base64`/`base64url`/`hex`/`ascii85`). `codec.Available()` returns the live list if you would rather ask the registry than trust this page. See the [codec page](../data/codec/) for the full surface.

## Hello, logger

The structured logger writes to any sink you point it at. The simplest call is the package-level `Info`/`Warn`/`Error`/`Debug` set:

```go
package main

import (
    "context"

    "github.com/kitsunium/sdk/pkg/v1/observe/logger"
)

func main() {
    lg, err := logger.Default()
    if err != nil {
        panic(err)
    }

    ctx := context.Background()
    logger.Info(ctx, lg, "service started",
        logger.String("env", "prod"),
        logger.Int("port", 8080),
    )
}
```

For a more readable hot path use the chainable builder (same 1 alloc/emit as the variadic form — it buys ergonomics, not allocations):

```go
logger.Build(lg, logger.LevelInfo).
    Str("env", "prod").
    Int("port", 8080).
    Send(ctx, "service started")
```

See the [logger page](../observe/logger/) for sink composition (multi / async / route / failover / sample / recover / tee / encwrite) and the perf rows that back the 1-alloc-per-emit figure.

## Hello, errs

The SDK emits typed errors with dotted-quad codes. Consumer code introspects with the `Of`-accessors:

```go
package main

import (
    "fmt"

    "github.com/kitsunium/sdk/pkg/v1/data/codec"
    "github.com/kitsunium/sdk/pkg/v1/errs"
)

func main() {
    // Trigger a known failure path.
    _, err := codec.Marshal(codec.Format("not-a-real-format"), nil)
    if err == nil {
        return
    }

    if code, ok := errs.CodeOf(err); ok {
        reason, _ := errs.ReasonOf(err)
        public, _ := errs.PublicOf(err)
        fmt.Printf("code=%s reason=%s\n", code, reason)
        fmt.Printf("safe to surface: %q\n", public)
        // PrivateOf(err) is diagnostic-only — never put it in a user-facing channel.
    }
}
```

The `errs` package never lets consumer code FORGE an SDK error — only introspect one. See the [errs page](../errs/) for the full accessor list (`HTTPStatusOf`, `ExitCodeOf`, `HasCode`, `NewPrefixMatcher`, …).

## Putting it together

A typical entry point wires the three packages into a single boot sequence:

```go
package main

import (
    "context"
    "os"

    "github.com/kitsunium/sdk/pkg/v1/data/codec"
    "github.com/kitsunium/sdk/pkg/v1/errs"
    "github.com/kitsunium/sdk/pkg/v1/observe/logger"
)

func main() {
    lg, err := logger.Default()
    if err != nil {
        // Bootstrap failures pre-logger: write the typed code to stderr.
        if code, ok := errs.CodeOf(err); ok {
            _, _ = os.Stderr.WriteString(fmt.Sprintf("boot failed: %s\n", code))
        }
        os.Exit(errs.ExitCodeOf(err))
    }

    ctx := context.Background()
    raw, err := codec.Marshal(codec.JSON, map[string]any{"booted": true})
    if err != nil {
        logger.Error(ctx, lg, "marshal failed",
            logger.String("code", fmt.Sprintf("%v", errs.CodeOf(err))),
        )
        os.Exit(errs.ExitCodeOf(err))
    }
    _ = raw
}
```

## Where to go next

- [Concepts](../concepts/) — the four-layer model (kernel → core → service → pkg/v1), the error code allocation table, codec dispatch semantics
- [codec](../data/codec/), [errs](../errs/), [logger](../observe/logger/) — full Go doc surface per package, with the inline benchmarks at the bottom of each page
- [Changelog](../changelog/) — what changed across releases
- [For contributors ↗](../contributors/) — ADRs, verification gates, benchmark methodology

If you hit something that doesn't behave as documented, the `errs` introspection accessors are the fastest way to attach the right context to a bug report: dump `CodeOf(err)`, `ReasonOf(err)`, and the value of `PublicOf(err)` so we can locate the failure path without guesswork.

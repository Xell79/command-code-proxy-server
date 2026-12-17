# AGENTS.md — Agent Guidelines for command-code-proxy-server

This document outlines architecture, conventions, security
guidelines, and development workflows for AI agents working
in this repository.

## Project Overview

`command-code-proxy-server` is a lightweight, high-performance
OpenAI-compatible reverse proxy for the CommandCode API
(`api.commandcode.ai`). It translates OpenAI
`/v1/chat/completions` and `/v1/responses` requests into
CommandCode format and streams responses back as Server-Sent
Events (SSE) or single JSON payloads.

Designed for resource-constrained deployments (thin VPS):

- Single statically linked binary (~10 MB stripped, no CGO).
- Minimal runtime dependencies (standard library + `github.com/google/uuid`).
- Idle RSS memory usage ~5 MB.

## Repository Architecture

```text
.
├── main.go                      # CLI entrypoint, flag parsing, startup info
├── go.mod / go.sum              # Go module definition
├── README.md                    # User documentation and usage guide
├── AGENTS.md                    # Agent instructions and architectural guide
├── .env.example                 # Sample environment configuration
├── systemd/
│   └── ccproxy.service          # Production systemd service unit
└── internal/
    ├── api/                     # Data schemas
    │   ├── commandcode.go       # CommandCode API internal request/response structs
    │   └── openai.go            # OpenAI API request/response structs
    ├── proxy/                   # Core translation and proxy logic
    │   ├── auth.go              # Client whitelist authentication & key resolution
    │   ├── auth_test.go         # Authentication unit tests
    │   ├── build_test.go        # BuildRequest and token clamping tests
    │   ├── catalog.go           # Dynamic model catalog background fetcher
    │   ├── catalog_test.go      # Dynamic catalog tests
    │   ├── convert.go           # OpenAI <-> CommandCode message and tool converter
    │   ├── convert_test.go      # Conversion unit tests
    │   ├── model.go             # Model aliases, catalog resolution, context lengths
    │   ├── model_test.go        # Model mapping and context length unit tests
    │   ├── privacy.go           # Caller id, public errors, loopback helper
    │   ├── privacy_test.go      # Privacy regression tests
    │   ├── proxy.go             # HTTP handlers, retry loop, error classification
    │   ├── ratelimit_test.go    # Throttling/quota classification tests
    │   ├── responses.go         # Responses streaming/non-streaming logic
    │   ├── responses_test.go    # Responses API protocol and session tests
    │   ├── retry_test.go        # Upstream 5xx retry logic tests
    │   ├── session.go           # Caller-scoped response store, byte caps
    │   ├── session_test.go      # Session store unit tests
    │   ├── stream_decode.go     # NDJSON decode; transport text is not logged
    │   ├── stream_test.go       # Streaming and error handling tests
    │   ├── think.go             # Reasoning extractor & <think> parser
    │   └── think_test.go        # Reasoning extraction tests
    ├── server/                  # HTTP server configuration
    │   └── server.go            # Routing, body limits, timeouts, bind check
    ├── update/                  # Version checks
    │   └── update.go            # GitHub releases/tags version checker
    └── version/                 # Upstream client version advertisement
       ├── version.go           # Pinned Baseline with startup Resolve()
       └── version_test.go      # Version constant and resolution tests
```

## Core Principles & Constraints

1. **Minimal Dependencies**:
   - Prefer Go standard library for all functionality.
   - Do not add heavy web frameworks (Gin, Fiber, Echo) or complex ORMs/parsers.
   - Keep binary stripped and static (`CGO_ENABLED=0`).

2. **Language Policy**:
   - All documentation, code comments, error messages,
     and commit messages must be strictly in **English**.
   - No Cyrillic, Chinese, Japanese, Korean, or other
     non-English text in source code or docs.

3. **Privacy, Secrets, and PII Policy**:
   - Never commit tokens, API keys, passwords,
     private keys, or certificates.
   - Do not put personal email addresses in new commits,
     source, docs, or examples. Public GitHub handles and
     repository URLs used for attribution are fine.
   - Permitted IP addresses for configuration examples
     and tests: loopback (`127.0.0.0/8`, `::1`) and
     any-interface bind (`0.0.0.0`, `::`).
   - Permitted domain names for mockups and examples:
     `example.com`.
   - Real domain names in code are restricted to
     legitimate service endpoints
     (`api.commandcode.ai`, `commandcode.ai`,
     `github.com`, `api.github.com`,
     `registry.npmjs.org`).

4. **Security Standards**:
   - **Timing Attack Prevention**: Client authentication
     checks against the key whitelist must use constant-time
     comparisons (`subtle.ConstantTimeCompare`).
   - **Header Flexibility**: Accept client credentials from
     both `Authorization: Bearer <key>` and `x-api-key`.
   - **Request Size Limiting**: Wrap incoming request bodies
     with `http.MaxBytesReader` capped at 32 MB to prevent
     memory exhaustion attacks.
    - **Slowloris & Connection Timeouts**: Set
      `ReadHeaderTimeout` (15s), `ReadTimeout` (60s), and
      `IdleTimeout` (120s) on `http.Server`. Leave
      `WriteTimeout` unset. Generation handlers clear the
      read deadline after the body is buffered so a long
      SSE stream is not cut by `ReadTimeout`.
   - **Safe Network Binding**: Default to `127.0.0.1`.
     A non-loopback bind must refuse to listen unless a
     client whitelist is set (`-auth-keys` / `CCP_AUTH_KEYS`).
     Loopback is an empty host, `localhost`, `127.0.0.1`,
     and `::1`. `0.0.0.0` and `::` are not loopback.
     Do not treat an unparsable host as loopback.
   - **Whitelist keys stay local**: A configured whitelist
     credential is not an upstream secret. Do not forward it
     when no server key is set. An open proxy still forwards
     the client key.

5. **Upstream Protocol Reliability**:
   - Pinned CLI version: `internal/version.Baseline`
     avoids blocking network calls on the request path.
     `version.Resolve()` queries npm once on startup with
     a 5s timeout and freezes the value for the process lifetime.
   - Content normalization: Ensure message parts are never
     serialized as `content: null`.
   - Multimodal input: Translate `image_url` to CommandCode
     image wire parts.
   - Client disconnect propagation: Always pass `r.Context()`
     to upstream requests to abort upstream work upon client disconnect.
   - Stream completion guarantee: Chat SSE always terminates
     with `[DONE]`, including after an explicit error frame.
     A dropped stream is not a successful `stop`. Responses
     uses `response.incomplete` for refusal, length, truncation,
     and upstream errors. Do not replay after any client output.
   - Unsupported generation controls (`tool_choice` other than
     `auto`, JSON `response_format`, non-empty `stop`, `n` other
     than 1, and similar) return HTTP 400. SDK defaults and
     `user` / `metadata` are accepted no-ops.
   - Upstream generate client has no overall Timeout. Dial, TLS,
     header, and read-idle budgets apply. `stream_options.include_usage: false`
     suppresses usage; omitted or true keeps it when known.
   - SIGTERM/SIGINT drains for 30s via `http.Server.Shutdown`, then
     `Close`. The signal context is not request `BaseContext`.
     Catalog fetches use a child of that context and must not
     outlive shutdown.
   - Informative error handling: If upstream returns an
     empty HTTP 200 body, detect it early via byte peeking
     and return HTTP 502 with context length guidance.
   - Thinking disable: `thinking.type=disabled` and
     `reasoning_effort=none` must set `enable_thinking: false`.
   - Model prefixes: Strip `command-code/` / `commandcode/`
     before alias mapping.
   - Token clamping: `params.max_tokens` is hard-clamped to
     the upstream 200,000 ceiling to prevent `400 "Too big"` errors.
   - Unbounded line reading: Stream parsing uses `bufio.Reader`
     so events larger than 1 MB (e.g. tool calls carrying files)
     do not abort the connection.
   - Throttling classification: Upstream rate limit and quota
     errors are mapped to OpenAI 429 semantics (`rate_limit_error`
     with `Retry-After`, `insufficient_quota`).
   - Transient 5xx retries: Upstream 5xx errors are retried up
     to 3 times with linear backoff (1s/2s) before reporting failure.
   - Dynamic catalog: Background refresher updates available
     models every 6 hours, falling back to built-in static definitions.
     A failed refresh retries after 5 minutes. The fetch is a child of
     the shutdown context and must not outlive it.
   - Logging and client errors: stderr records method, path, duration,
     mapped model, message count, body size, and stream flag. It does
     not record the client address, the client key, the prompt, or the
     upstream body. Upstream failures are logged as a status and a
     classified type only. Transport errors are not logged with their
     text. Do not copy an upstream body into a client message; use the
     fixed sentences in `privacy.go`. A missing `previous_response_id`
     and a cross-caller lookup must produce the same client error.
     `Proxy.Debug` is unused on the request path. `main.go` hard-codes
     `debugLogging` to false. Do not enable body logging for real prompts.
   - Session retention: `previous_response_id` entries are in-memory,
     caller-scoped, and not written to disk. The owner is `callerID`
     (SHA-256 of a fixed prefix plus the credential), not the raw key.
     Do not store a conversation at or above `sessionByteBudget` (1 MiB),
     and do not exceed `maxSessionBytes` (8 MiB) process-wide. An empty
     credential shares one owner. TTL remains 1 hour, with at most 1000
     entries. Oldest entries are dropped first.
    - Upstream redistribution: no `LICENSE` was found in this tree, in
      local `upstream/main`, or via GitHub
      `GET /repos/dev2k6/command-code-proxy-server/license`
      (404, `license: null`, checked 2026-12-16). Keep the `dev2k6`
      attribution and the existing module path. Do not add a license file
      or name a license. Rights to redistribute were not verified.
   - History: `.gitignore` does not remove data already committed.
     Do not treat a new ignore rule as a history scrub.

## Development Workflows

### Building the Project

```bash
# Standard local build
go build -trimpath -o command-code-proxy main.go

# Production stripped binary (Linux amd64)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" -o bin/command-code-proxy main.go
```

### Running Tests

```bash
# Run all unit tests
go test -v ./...

# Run tests with race detector
go test -race ./...
```

### Planning & Execution Guidelines

- Before making multi-step modifications, write a plan file in `.kilo/plans/<YYYY-MM-DD>-<short-description>.md`.
- Keep steps updated as they are completed.
- Run tests and execute the linter subagent after modifying code or documentation.

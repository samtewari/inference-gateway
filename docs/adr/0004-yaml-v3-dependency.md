# ADR 0004: Adopt `gopkg.in/yaml.v3`

## Status

Accepted (v0.7.1)

## Context

The initial configuration loader used a hand-written YAML subset parser, which risked diverging from standard YAML syntax on nested structures, lists, and strict unknown-field checks.

## Decision

Use `gopkg.in/yaml.v3` with `dec.KnownFields(true)` as a direct dependency in `go.mod`.

## Consequences

- Standard YAML parsing with strict rejection of unknown configuration keys.
- One extra direct dependency beyond the original `prometheus/client_golang` module (`google/uuid` was never added because UUID v4 generation uses standard library `crypto/rand`).

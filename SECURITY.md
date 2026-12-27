# Security Policy

## Reporting a Vulnerability

Do not open public issues for suspected security vulnerabilities. Report them privately to the repository maintainer via GitHub security advisories or direct contact with reproduction steps and affected commit/tag.

## Security Posture

- Container images (`deploy/Dockerfile`) build static `CGO_ENABLED=0` binaries on `gcr.io/distroless/static:nonroot`.
- Kubernetes manifests run as UID/GID `65532` with `allowPrivilegeEscalation: false`, `readOnlyRootFilesystem: true`, and all Linux capabilities dropped.
- Strict request body limits (`max_request_body_bytes`), timeouts (`request_timeout`, `first_byte_timeout`, `stream_idle_timeout`), TCP frame size limits (`tcp.max_frame_size`), and optional strict JSON/Content-Type validation (`validation.strict`) bound resource usage.
- TLS termination, authentication, and per-tenant rate limiting are intentionally out of scope and should be enforced by an API gateway or ingress in front of `inference-gateway`.
- CI runs `govulncheck` and Dependabot monitors `gomod`, `github-actions`, and `docker` weekly.

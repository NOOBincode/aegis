# Cross-Language Contract Guide

Use this guide when adding or changing payloads shared by Go, Python, TypeScript, JSONL, SSE, or OpenAPI.

## Ownership

- `contracts/` owns language-neutral AIOps JSON Schema, examples, and OpenAPI.
- `api/v1alpha1/` owns Kubernetes CRD Go types. It does not replace the language-neutral incident contracts.
- Consumers decode at the process boundary. CLI, Web, and Agent code must not maintain private copies of the same fields.

## Validation Boundaries

- Closed protocol objects use `additionalProperties: false`. Open key-value objects must be explicit and need consumer-specific validation.
- Structured queries reject executable command fields at every nesting level. Tool adapters still validate the complete query shape.
- A valid ActionProposal is only a proposal. Existing L2 policy, approval, authority, precondition, and Runtime checks remain mandatory.
- Evidence file URIs must resolve inside the configured evidence root. Reject traversal and symlink escapes before reading.
- Schema validation does not prove evidence existence, reference integrity, approval validity, safe execution, or recovery.

## Events and Stores

- The server-side event writer owns event IDs, sequence numbers, incident versions, and payload hashes.
- IncidentEvent is the incident timeline. The existing harness journal remains the operation audit log.
- Incident and ChangeRequest have separate recovery authorities. Projections must not write ChangeRequest status.

## Versioning

Frozen closed schemas require compatibility proof for every field or validation change. Adding a field can break old consumers, so field additions, removals, renames, type changes, and semantic changes require a new version and a dual-read or migration plan.

Keep existing readers and writers available during migration. Verify old and new paths before removing either one; do not perform destructive contraction as part of the initial expansion.

## Tests

- Compile every schema and validate positive examples with the repository-pinned validator.
- Add a negative test for each security or required-field rule, including nested input where applicable.
- Check cross-example references when examples represent one incident.
- Embed fixtures in Go contract tests so tests do not read evidence paths, the network, a cluster, or a model.
- Run `go test ./contracts` and ensure root and multi-module unit-test entry points include the package.

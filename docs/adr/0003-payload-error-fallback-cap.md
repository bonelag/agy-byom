# Cap fallbacks on request-level rejections at two attempts, independent of routing.fallbackOnStatuses

When an upstream rejects the request itself (an HTTP 400, an invalid thought signature, or a tool-protocol mismatch), the gateway marks that provider endpoint as failed for the request, skips every other target served by the same API dialect and host, and stops the fallback walk after two such rejections in total. The cap applies even when `routing.fallbackOnStatuses` lists `400`, `4xx` or `any`.

This is deliberate: a request-level rejection is a property of the payload, not of the target, so retrying it across a pool of same-vendor keys and models cannot succeed and only burns quota and circuit-breaker health. The author of the fallback-status work measured a single bad parameter walking a 153-attempt fallback list before this cap, and ending after 2 attempts with it.

Statuses that describe one target rather than the request (`401`, `402`, `403`, `404`, `429`, `5xx`) are never capped; the operator can opt them into fallback through `routing.fallbackOnStatuses`.

## Considered Options

- **Let `routing.fallbackOnStatuses` fully control `400` failover** (the "opt-in failover" asked for in issue #36): rejected because a pool of same-vendor models would still try every entry, and `any` would reproduce the storm the cap exists to stop.
- **Never fall back on any `4xx`**: rejected because `401`, `402`, `403` and `404` are expected per-target conditions in pools that mix credentials and tiers, and must be able to fail over.

## Consequences

- A pool of models behind one endpoint gets at most one try for a payload error, and the whole request at most two tries across distinct endpoints. The limit is fixed in code, not configurable.
- Moderation refusals are not payload errors: they stay breaker-neutral and fail over only when their status is listed in `routing.fallbackOnStatuses`.

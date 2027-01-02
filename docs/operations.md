# Operations

## Probes

Use the probes from the deployment environment:

```text
GET /healthz  process is alive; does not query PostgreSQL
GET /readyz   startup and schema preparation finished, shutdown has not started; does not query PostgreSQL
```

`/healthz` is suitable for a liveness check. `/readyz` is suitable for traffic
routing and reports `503` once shutdown begins. Neither probe queries
PostgreSQL, so idle instances can close pooled database connections instead of
waking PostgreSQL on every probe. Startup still verifies database connectivity
and schema preparation before the HTTP server starts listening. The complete
HTTP contract is in the [API reference](api.md#health-and-readiness).

## Logs

Successful health and readiness probes are not logged. Other requests use
structured JSON logs containing the method, requested path, status, and
duration. The path excludes the query string.

With Docker Compose, follow the Feedway logs with:

```bash
docker compose logs -f feedway
```

Inspect PostgreSQL separately when readiness fails:

```bash
docker compose ps
docker compose logs postgres
```

## Retention

Retention runs once at startup and then every 24 hours. It keeps entries for 30
days by default. Override the default only when the deployment has a concrete
reason:

```text
RETENTION_DAYS=90
```

The setting must be a positive integer.

The feed's `_feedway.truncated` flag reports whether `FEED_RESPONSE_MAX_ENTRIES`,
the 4 MiB stored HTML read budget, or the 4 MiB response limit omitted matching
entries still stored in PostgreSQL. A filtered
feed counts only its own entries. The flag does not report
entries already deleted by retention. A truncated feed remains a valid `200`
response and does not prevent new publications. See
[feed completeness](api.md#feed-completeness) for the contract.

Increase `FEED_RESPONSE_MAX_ENTRIES` to return more entries when both byte limits allow it.
This does not extend database retention. The default is 100; see the
[configuration guide](deployment.md#environment-variables) for limits and setup.

JSON attachments are stored in the same database row as their entry and expire
with it. After cleanup, both `/entries/{id}` and `/entries/{id}/data.json`
return `404`. A feed reader may retain a copy of the HTML and an attachment URL;
the URL is not a backup of the JSON document.

## Feed assignment

Feed identifiers are values on entries, not separately created objects. A
valid identifier needs no registration or environment setting. The aggregate
`/feed.json` includes all retained entries; `/feeds/{feed}/feed.json` includes
only entries assigned to that exact identifier. Entries without an identifier
remain in the aggregate feed only. A valid feed with no retained entries
returns an empty feed.

The public home page at `/` discovers named feeds from retained entries.
New feed identifiers appear after publishing; when retention deletes the last
entry for an identifier, its list item disappears. Unassigned entries do not
create a home-page item. See [the home-page contract](api.md#browse-available-feeds).

The startup schema upgrade preserves existing rows and leaves their `feed`
value `NULL`; it does not classify or move them. A publisher can assign a feed
on new entries. Operators can deliberately reassign a retained entry with SQL:

```sql
UPDATE entries
SET feed = 'daily-briefing'
WHERE id = 'entry-id';
```

The public entry ID remains unchanged. If the target feed already has the same
content, the `(feed, content_hash)` uniqueness constraint rejects the update.
There is no public edit endpoint for reassignment.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| Compose says `API_TOKEN` or `DB_PASSWORD` is required | Create `.env` as shown in the [deployment guide](deployment.md#quick-start-with-compose). |
| Feedway rejects `API_TOKEN` | Generate a 64-character hexadecimal token with `openssl rand -hex 32`. |
| Startup fails or `/readyz` is unreachable | Check `docker compose ps` and the PostgreSQL logs; Feedway starts HTTP only after connecting and preparing the schema. |
| `/readyz` returns `503` | The process is shutting down; check whether the container is stopping or restarting. |
| Publishing returns `401` | Check the `Authorization: Bearer ...` header and the credential value. |
| Publishing returns `422` | Check the HTML limits and sanitization, and verify that `feed` is a valid lower-case identifier. |
| Port 8080 is already allocated | Stop the conflicting process or change the published host port in Compose. The container listens on port 80 by default. |

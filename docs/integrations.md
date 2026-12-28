# Connecting a bot or another service to MultiProtocol

Use a separate API token for each integration. In panel settings, open Integrations, create the token and copy the secret immediately. The panel stores a hash and cannot display the token again. Keep the full panel URL and token out of client apps, source control, logs and support tickets. To rotate a token, issue a replacement, switch the client and revoke the old one.

API tokens and webhooks are optional. Restoring a panel backup invalidates the tokens and clears webhook destinations and pending deliveries. Recreate them after a restore.

## Requests

Append `api/v1` to the **administrator URL** including its secret path, rather than to a subscription URL. Use HTTPS with a trusted or explicitly pinned certificate. Requests must carry `Authorization: Bearer <token>`. All writes, including DELETE, require `Content-Type: application/json`.

```bash
# PANEL_URL includes the secret path. Load MP_TOKEN from your secret manager.
curl --fail-with-body --silent --show-error \
  -H "Authorization: Bearer $MP_TOKEN" \
  "${PANEL_URL%/}/api/v1/users"
```

Each token can have up to four independent scopes. None grant administrative session access. They are panel-wide, not restricted to an individual group or to users created by that token.

| Scope | Method and path relative to api/v1 | Result |
| --- | --- | --- |
| `users:read` | `GET /users`, `GET /users/{id}` | All user summaries or one summary |
| `users:write` | `POST /users` | New user summary, HTTP 201 |
| `users:write` | `PUT /users/{id}/enabled` | Send `{"enabled":false}` or `{"enabled":true}` |
| `users:write` | `POST /users/{id}/extend` | Send `{"days":30}` (1–3660). Unlimited expiry remains unlimited |
| `users:write` | `POST /users/{id}/reset-traffic` | Send `{}` to reset the quota counter |
| `users:links` | `GET /users/{id}/links` | Subscription URLs and available connection profiles. Treat the response as a credential |
| `users:delete` | `DELETE /users/{id}` | Deletes the user, HTTP 204 |

Example creation body, with an explicit access group, a 100 GiB monthly allowance and an expiry. Use the numeric ID shown in **Users → Access groups**. **Omitting groupIds grants access to all inbounds by default.** Changing an existing user's group membership requires an administrator.

```json
{
  "name": "customer_428",
  "groupIds": [3],
  "trafficLimit": 107374182400,
  "resetPeriod": "month",
  "expireAt": "2030-01-01T00:00:00Z"
}
```

User summaries contain `id`, `name`, `enabled`, `status`, `trafficLimit`, `trafficUsed`, `speedLimitMbps`, `expireAt` and `groupIds`. Traffic values are bytes. A null expiry is unlimited. Store the returned ID. Do not retry an extension blindly after a lost response. Read the resulting expiry first.

An optional expiration and source IP or CIDR apply independently of scopes. IP checks use the direct TCP peer. Forwarded headers are ignored. Behind a reverse proxy the peer is the proxy. The panel accepts up to 64 tokens and rate-limits the API to 120 requests per source IP per minute. A missing, revoked or expired token returns HTTP 401. Missing permissions and disallowed source addresses return 403. Back off on 429. The panel keeps the last 500 recognized-token calls across integrations and displays the newest 100, excluding request bodies, tokens, query parameters and the panel's secret path.

## Webhooks

In Integrations add a public HTTPS endpoint with a DNS hostname and select the events that the service needs. Only public IPv4 destinations on the default HTTPS port are supported. URLs with credentials, explicit ports, query strings or fragments are rejected. Redirects are never followed. The destination and signing secret are encrypted at rest. Copy the signing secret at creation time. Use it only to verify deliveries from this endpoint.

The panel sends a JSON POST. A delivery contains a stable random `id`, event `type`, timestamp `at` in UTC, and the affected resource where applicable.

```json
{"id":"c1f3a332a74d483a98c591f3de048a33","type":"user.expired","at":"2030-01-01T00:00:05Z","userId":42}
```

| Events | Resource |
| --- | --- |
| `user.created`, `user.updated`, `user.deleted` | `userId`. User creation, account settings or quota reset, removal. Routine traffic increments do not trigger updates |
| `user.limited`, `user.throttled`, `user.expired`, `user.restored`, `user.device` | `userId`. Panel status and device events |
| `core.up`, `core.down` | `core` name |
| `node.up`, `node.down` | `node` name |

Verify each request before decoding JSON. Use the exact bytes received, including any whitespace. The signing key is the full secret string, including the `wh_` prefix. The timestamp header contains Unix seconds. The signature is a lowercase hexadecimal HMAC-SHA256 with a `sha256=` prefix. Example verifier for Python 3 follows.

```python
import hmac
import time

def valid_delivery(headers, raw_body: bytes, secret: str) -> bool:
    ts = headers.get("X-MultiProtocol-Timestamp", "")
    supplied = headers.get("X-MultiProtocol-Signature", "")
    if not (ts.isascii() and ts.isdecimal() and len(ts) <= 12):
        return False
    if not supplied.isascii() or abs(time.time() - int(ts)) > 300:
        return False
    signed = ts.encode("ascii") + b"." + raw_body
    expected = hmac.new(secret.encode("utf-8"), signed, "sha256").hexdigest()
    return hmac.compare_digest(supplied, "sha256=" + expected)
```

Keep receiver clocks synchronized. Deduplicate authenticated events by ID in durable storage. Respond with a 2xx status after accepting the delivery. Each request has a five-second timeout. After timeouts, network errors or other HTTP statuses the panel retries after 10 seconds, one minute, five minutes and 30 minutes. Retries reuse the ID and refresh the signature timestamp.

Up to eight webhooks can be configured, each with a persistent queue of the newest 512 pending deliveries. The queue discards the oldest pending entries if full. Events can arrive out of order or more than once. Removing a destination clears its queued events. A request already in flight may still complete. Use the read API periodically to reconcile state, especially after outages or restores.

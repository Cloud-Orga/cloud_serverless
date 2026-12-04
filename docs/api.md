# API and Discord commands

Everything enters through the API Gateway `pixel-gw` (see the [architecture](architecture.md)). This document describes
what a client can call and what it gets back. The gateway definition is
[`infra/serverless/openapi/pixel-api.yaml.tftpl`](../infra/serverless/openapi/pixel-api.yaml.tftpl).

The base address of an environment is its gateway address (see the [README](README.md#environments)). Below, `$GW`
stands for it, for instance `https://pixel-gw-diq69sl7.ew.gateway.dev` on `prd`.

## 1. Overview

| Route | Purpose | Authentication |
| --- | --- | --- |
| `POST /draw` | Ask to draw one pixel (asynchronous) | API key **and** the user's Discord token |
| `GET /pixel` | Read one pixel | API key |
| `POST /discord` | Receive Discord interactions (slash commands) | Discord's Ed25519 signature, **no** API key |
| `GET /discord` | Warm-up probe | none |
| `OPTIONS /draw`, `OPTIONS /pixel` | CORS pre-flight | none |

Formats: requests and answers are JSON (`application/json`), over HTTPS only.

### The grid and the colours

- The grid is **10 000 × 10 000**: `x` and `y` are integers from `0` to `9999`. The origin `(0, 0)` is the top-left corner.
- A colour is **the number of a palette entry**, not an RGB code. The palette is
  [`config/palette.json`](../config/palette.json): 16 colours numbered `1` to `16` (for example `1` = white, `2` = light
  grey). `0` means "empty pixel" and cannot be drawn.
- The grid is split into **chunks** of 500 × 500 pixels, named `cx_cy` (for example the pixel `(4975, 5065)` belongs to
  chunk `9_10`).

### Correlation identifier

Every answer of `POST /draw` and `POST /discord` carries an `X-Correlation-Id` header. A client may send its own
`X-Correlation-Id` to follow a request; otherwise one is generated. The same identifier is written in the logs of every
function that handles the request, which makes a request easy to find (see [observability](observability.md)).

## 2. Authentication

| Mechanism | Where | How |
| --- | --- | --- |
| **API key** | `POST /draw`, `GET /pixel` | Header `x-api-key: <key>`. Checked by the gateway: a missing or wrong key gets `401` before any function runs. |
| **Discord token** | `POST /draw` | Header `Authorization: Bearer <access token>`, the token the user got from Discord OAuth2. The gateway moves it to `X-Forwarded-Authorization`; `proxy` reads it and asks Discord who owns it (`GET /users/@me`). The Discord user identifier becomes the author of the pixel. |
| **Ed25519 signature** | `POST /discord` | Headers `X-Signature-Ed25519` and `X-Signature-Timestamp`, added by Discord. `discord-proxy` checks them with the application's public key. |

The API key is **not a secret**: the browser front sends it, so anybody who opens the page can read it. It only stops
random traffic. What identifies and limits a person is the Discord token (see [security](security.md)).

## 3. `POST /draw`

Asks to draw one pixel. The answer only says that the request was **queued**; the pixel is written a moment later.

**Request**

```http
POST /draw HTTP/1.1
x-api-key: <key>
Authorization: Bearer <discord access token>
Content-Type: application/json

{ "x": 4975, "y": 5065, "color": 3 }
```

| Field | Type | Rule |
| --- | --- | --- |
| `x`, `y` | integer | from 0 to 9999 |
| `color` | integer | a palette number (1 to 16) |

**Success: `202 Accepted`**

```json
{ "event_id": "9f1c…", "correlation_id": "05a7…" }
```

**Errors.** The body is `{ "error": "<message>", "correlation_id": "<id>" }`. The messages are written in French in the
code; they are quoted here with a translation.

| Code | `error` | Meaning |
| --- | --- | --- |
| 400 | `JSON invalide` | the body is not valid JSON |
| 400 | `x et y doivent être des entiers entre 0 et 9999` | out of the grid, or missing |
| 400 | `color doit être un numéro de la palette` | unknown colour |
| 401 | (gateway) | no API key, or a wrong one |
| 401 | `authentification requise` | no `Authorization` header |
| 401 | `jeton invalide` | Discord refuses the token |
| 405 | `POST uniquement` | wrong method |
| 423 | `dessin en pause` | an administrator paused drawing (`/admin pause`) |
| 503 | `authentification indisponible` | Discord could not be reached to check the token |
| 503 | `état de la toile indisponible` | the pause state could not be read |
| 503 | `file indisponible` | the message could not be queued: try again |

**What `202` does not guarantee**

- The pixel can still be **dropped** afterwards. If the user went over their rate limit, `draw-pixel` accepts the message
  and drops it without an error (retrying would not help). Nothing is sent back to the client: the front reads the
  user's `ratelimits/{user}` document to know it (see [storage](storage.md)).
- A pixel published **before** the last `/admin clear` is ignored.
- If two people draw on the same pixel, the **most recent** message wins, even if they arrive out of order.

**Rate limit.** Per user and per minute. The default is **20 000** (above which pixels are no longer counted, so the limit
is effectively off). `/admin ratelimit` lowers it for everyone or for one person; `0` blocks drawing.

## 4. `GET /pixel`

Reads one pixel.

```http
GET /pixel?x=4975&y=5065 HTTP/1.1
x-api-key: <key>
```

**Success: `200 OK`**, with `Cache-Control: no-store` (a pixel can change at any time).

```json
{
  "x": 4975, "y": 5065,
  "color": 3, "color_name": "Gris",
  "empty": false,
  "user_id": "2674…", "user_name": "psyko", "user_avatar": "a1b2…", "chunk": "9_10",
  "updated_at": "2026-11-30T14:58:24.745Z"
}
```

An **empty cell is not an error**: it answers `200` with `"empty": true`, `"color": 0` and `"color_name": "vide"`, and
without `user_id`, `chunk` or `updated_at`. A pixel drawn before the last `/admin clear` also counts as empty.
`user_name` and `user_avatar` come from `users/{user_id}`: they are absent when the author has not drawn since names were
recorded, and `user_avatar` when the author has the default Discord avatar.

| Code | Meaning |
| --- | --- |
| 400 | `x` and `y` must be integers from 0 to 9999 (strict: `3abc`, `3.5` or a missing parameter are refused) |
| 401 | (gateway) no API key, or a wrong one |
| 405 | wrong method |
| 500 | `lecture impossible`: the database could not be read |

The error bodies of `GET /pixel` are plain text, not JSON.

## 5. CORS

Browsers can call `POST /draw` and `GET /pixel` only from the origins listed in the `cors_allowed_origins` variable of the
environment (the front's address, plus `http://localhost:3000` on `dev`). There is no wildcard.

- The pre-flight `OPTIONS` has **no API key and no token** (the browser does not send them), so the functions only check
  the origin: `204` if it is allowed, `403` if not.
- `POST /draw` allows the headers `Authorization`, `Content-Type`, `X-Api-Key` and `X-Correlation-Id`, and exposes
  `X-Correlation-Id`. `GET /pixel` allows `X-Api-Key` and `Content-Type`. Pre-flight answers are cached for one hour.
- Errors carry the CORS headers too, so that the browser shows the real error and not a CORS one.

Calls without an `Origin` header (`curl`, Discord) are not affected.

## 6. `POST /discord`

Discord calls this route for every slash command, and once when the endpoint is saved in the developer portal. It is
never called by our own front.

- **Signature.** A request with a missing or wrong signature gets `401 {"error": "signature invalide"}`.
- **Ping.** Discord's verification ping (type 1) gets `{"type": 1}`.
- **Refused commands still get `200` and a readable message** (invalid options, drawing paused, and so on). An HTTP
  error status would show Discord's "The application did not respond", hiding the real reason. Only a request that is
  not a valid Discord request (bad signature, malformed body) gets an error status.
- **Three seconds.** Discord expects the answer within 3 seconds: see the deferred replies below.

`GET /discord` returns `200 {"status": "ok"}` with no signature and no effect. A Cloud Scheduler job calls it every 5
minutes so that the gateway never goes to sleep.

## 7. Discord commands

The commands are registered with [`scripts/register_discord_commands.sh`](../scripts/register_discord_commands.sh). The
script **replaces the whole list** of commands of the application (a command that is not in it disappears from Discord),
and it asks for the bot token without showing it.

| Command | Options | Answer |
| --- | --- | --- |
| `/draw` | `x` (0 to 9999), `y` (0 to 9999), `color` (a choice taken from the palette) | immediate |
| `/get` | none | deferred, then the image of the grid |
| `/snapshot` | none | deferred, then a signed link to a dated image |
| `/admin pause` | none | deferred, visible only to its author |
| `/admin resume` | none | idem |
| `/admin clear` | none | idem |
| `/admin ratelimit` | `limit` (0 or more), `user` (optional) | idem |
| `/ping` | none | `pong` (a temporary test command) |

The choices of `color` come from `config/palette.json` when the commands are registered, so changing the palette means
registering the commands again.

### `/draw`

Takes the same path as the web (`pixel-events`, then `draw-pixel`) and answers in the same HTTP response:

- success: `Pixel envoyé en (x, y) : <colour name>` (visible by everyone);
- refusals, visible only to the author: invalid options, `Le dessin est en pause.`, or
  `Impossible d'envoyer le pixel, réessayez.`

The same rules apply as for `POST /draw` (rate limit, ordering, `/admin clear`).

### `/get` and `/snapshot`

The proxy answers "thinking…" within 3 seconds, and `render-grid` edits that message later (within 15 minutes, the
validity of the interaction token).

- `/get` shows the grid as an image **attached** to the message when it is at most 8 MiB; if it is bigger, it is sent as a
  signed link instead (the file is kept one day).
- `/snapshot` always stores a **dated** image and sends a **signed link valid one hour**. The copies make a history
  (the bucket keeps previous versions for 7 days).
- Both add the time of the last pixel taken into account: images are built from tiles that are rebuilt **every 5
  minutes**, so a pixel drawn a minute ago may not be visible yet.

### `/admin`

Only users who hold a Discord **role listed in `admin_role_ids`** (a variable of the environment) can use it. Without a
configured role, or in a private message (where Discord sends no roles), nobody is an administrator. Others get
`Commande réservée aux administrateurs.` The answer is visible only to the author.

| Sub-command | Effect |
| --- | --- |
| `pause` | Stops drawing for everyone: `POST /draw` answers `423` and `/draw` answers "paused". Pixels already in the queue are still written. |
| `resume` | Restarts drawing. |
| `clear` | Empties the grid: every pixel published before this moment is ignored (the documents are not deleted), and a new snapshot is triggered so that `/get` shows an empty grid at once. |
| `ratelimit limit:N` | Sets the limit of pixels per minute **for everyone**. |
| `ratelimit limit:N user:@someone` | Sets it for **one user**, which takes priority over the global one. |

Details:

- `limit` is `0` or more. `0` blocks drawing, and `20000` or more means "unlimited" (the pixels are no longer counted).
- A change is taken into account **within 10 seconds** (the workers keep the value in memory for that long).
- Commands carry their publication time: if an older command arrives after a newer one, it is ignored (the answer says
  that a more recent pause, clear or limit was already applied), so replays and retries cannot undo a recent decision.
- If the action itself fails after several attempts, the user is told that it may not have been applied.

## 8. Quick checks with `curl`

```bash
# The gateway is awake (no key needed)
curl -s "$GW/discord"                          # {"status":"ok"}

# A bad signature is refused
curl -s -X POST "$GW/discord" -d '{}'          # {"error":"signature invalide", …}

# Reading a pixel needs the API key
curl -s "$GW/pixel?x=10&y=10" -H "x-api-key: $KEY"

# No API key: refused by the gateway
curl -s -o /dev/null -w "%{http_code}\n" "$GW/pixel?x=10&y=10"    # 401
```

Drawing from the command line needs a real Discord access token, which is not given in this repository.

## 9. Reading the gateway definition

The gateway is defined in an OpenAPI 2.0 file, [`pixel-api.yaml.tftpl`](../infra/serverless/openapi/pixel-api.yaml.tftpl)
(a Terraform template: the addresses of the functions are filled in at deployment).

| Key | Meaning |
| --- | --- |
| `securityDefinitions` | how a caller authenticates: here an API key in the header `x-api-key` |
| `security` | applies that rule to **every** route; a route that must be open (`/discord`, the pre-flights) removes it with `security: []` |
| `paths` | the routes of the gateway (`/draw`, `/pixel`, `/discord`) and their methods |
| `parameters` | what the route expects (the JSON body of `/draw`, the `x` and `y` query parameters of `/pixel`) |
| `x-google-backend.address` | the function that serves the route; the gateway calls it with an identity token of its own service account |

Changing a route means changing this file and deploying the `serverless` stack, which creates a new gateway configuration.

## 10. Source files

| Topic | Files |
| --- | --- |
| The gateway: routes, API key requirement, back ends | [`infra/serverless/openapi/pixel-api.yaml.tftpl`](../infra/serverless/openapi/pixel-api.yaml.tftpl), [`infra/serverless/main.tf`](../infra/serverless/main.tf) (`google_api_gateway_*`, `google_apikeys_key.pixel`) |
| `POST /draw` | [`proxy/function.go`](../app/functions/proxy/function.go) (the handler and its errors), [`proxy/auth.go`](../app/functions/proxy/auth.go) and [`proxy/authcache.go`](../app/functions/proxy/authcache.go) (the Discord token), [`proxy/pause.go`](../app/functions/proxy/pause.go), [`proxy/palette.go`](../app/functions/proxy/palette.go), [`proxy/publisher.go`](../app/functions/proxy/publisher.go) |
| `GET /pixel` | [`get_pixel/function.go`](../app/functions/get_pixel/function.go), [`get_pixel/store.go`](../app/functions/get_pixel/store.go), [`get_pixel/cleared.go`](../app/functions/get_pixel/cleared.go) |
| CORS | [`proxy/cors.go`](../app/functions/proxy/cors.go), [`get_pixel/cors.go`](../app/functions/get_pixel/cors.go), the variable `cors_allowed_origins` in [`infra/serverless/variable.tf`](../infra/serverless/variable.tf) |
| `POST /discord`, `GET /discord` | [`proxy/discord.go`](../app/functions/proxy/discord.go) (signature, `/draw`, deferred replies, warm-up probe) |
| `/get`, `/snapshot` | [`render_grid/function.go`](../app/functions/render_grid/function.go), [`render_grid/grid.go`](../app/functions/render_grid/grid.go), [`render_grid/store.go`](../app/functions/render_grid/store.go), [`render_grid/discord.go`](../app/functions/render_grid/discord.go) |
| `/admin` | [`admin_cmd/function.go`](../app/functions/admin_cmd/function.go) (the sub-commands and their messages), [`admin_cmd/admin.go`](../app/functions/admin_cmd/admin.go) (options and role check), [`admin_cmd/store.go`](../app/functions/admin_cmd/store.go), the variable `admin_role_ids` in [`infra/serverless/variable.tf`](../infra/serverless/variable.tf) |
| Rate limit | [`draw_pixel/ratelimit.go`](../app/functions/draw_pixel/ratelimit.go), [`draw_pixel/limits.go`](../app/functions/draw_pixel/limits.go) |
| The commands as Discord knows them | [`scripts/register_discord_commands.sh`](../scripts/register_discord_commands.sh), [`config/palette.json`](../config/palette.json) |
| A client of this API (the front) | [`app/frontend/src/draw/drawClient.ts`](../app/frontend/src/draw/drawClient.ts) (`POST /draw`), [`app/frontend/src/auth/discord.ts`](../app/frontend/src/auth/discord.ts) (OAuth2), [`app/frontend/src/data/rateLimitDoc.ts`](../app/frontend/src/data/rateLimitDoc.ts) (reads the limit) |
| Tests that show the expected behaviour | [`proxy/function_test.go`](../app/functions/proxy/function_test.go), [`proxy/discord_test.go`](../app/functions/proxy/discord_test.go), [`proxy/cors_test.go`](../app/functions/proxy/cors_test.go), [`get_pixel/function_test.go`](../app/functions/get_pixel/function_test.go), [`admin_cmd/function_test.go`](../app/functions/admin_cmd/function_test.go) |

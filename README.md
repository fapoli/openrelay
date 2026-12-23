# openrelay

![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)

A self-hosted UDP relay server for peer-to-peer multiplayer games. Players connect with a short code and password — no IP addresses, no port forwarding, no accounts.

---

## Features

- **Zero configuration for players** — host shares a code and password, that's it
- **Public lobby** — list visible sessions and inspect their peers before joining
- **Project isolation** — multiple games on the same instance, each with its own API key and session limits
- **No database** — entirely in-memory, zero infrastructure dependencies
- **Stateless sessions** — peers leave with one packet, and sessions and peers expire automatically after inactivity
- **Self-hosted** — deploy anywhere that runs Go or Docker

---

## Tech Stack

- **Go**
- **chi** — HTTP router
- **net/http** — HTTP signaling server
- **net (UDP)** — relay, standard library

---

## How it works

1. The host calls `POST /sessions` (optionally providing a `code` and a `password`) → receives `code`, `password`, `sessionToken`, `peerToken`, and `peerIndex: 1`
2. The host shares the code and password with their players out-of-band (in-game lobby, chat, etc.). To share the code before the game starts, generate it beforehand and send it as `code`
3. Each player calls `POST /sessions/:code/join`, with the password if there is one → receives `sessionToken`, `peerToken`, and their assigned `peerIndex`
4. All players open a UDP socket to the relay and prefix every packet with a 9-byte header: `[sessionToken (4 bytes BE)][peerToken (4 bytes)][targetPeerIndex (1 byte)]`
5. The relay identifies the peer via `peerToken`, then forwards the packet to the target peer (unicast) or all other peers (broadcast, `targetPeerIndex = 0xFF`), prepending the sender's `peerIndex` as a 1-byte header
6. Every peer keeps sending — game data or heartbeats — at least once per `PEER_TIMEOUT_MS`, otherwise it expires
7. A peer that is done sends a leave command, which frees its slot right away

The relay never inspects the payload of packets between peers — it only reads the 9-byte header to identify and route traffic, and prepends the sender index so clients can distinguish peers.

---

## Clients

- **Unity:** [OpenRelay-Unity](https://github.com/fapoli/OpenRelay-Unity), a package for Netcode for GameObjects that creates and joins sessions and routes traffic through the relay

For anything else, with or without an engine, use the [HTTP API](#api) and the [UDP packet format](#udp-packet-format) directly. Clients for other engines are welcome, Godot above all: see [Writing a client](#writing-a-client).

---

## Quick Start

### 1. Configure projects

Edit `projects.yaml`:

```yaml
projects:
  - id: example-game
    maxPeersPerSession: 16 # max peers per session, 1–254 (default: 16)
    maxSessions: 50 # max concurrent sessions, 0 = unlimited (default: 0)
    peerTimeoutMs: 2000 # overrides PEER_TIMEOUT_MS for this project's sessions (default: 0, meaning use it)
```

### 2. Set API keys

Generate a secret key for each project and set it as an environment variable. The name is derived from the project `id`: uppercased, hyphens replaced with underscores, `_API_KEY` appended.

```bash
openssl rand -hex 32
# copy the output: this is the key your game sends as "Authorization: Bearer <key>"
export EXAMPLE_GAME_API_KEY=<the key you copied>
```

So `example-game` → `EXAMPLE_GAME_API_KEY`. Your game client uses this key in the `Authorization` header when calling the HTTP API. Every project listed in `projects.yaml` must have its key set, and each project needs a distinct key.

### 3. Run

```bash
go run ./cmd/openrelay
```

The HTTP signaling server starts on port `3000` and the UDP relay on port `7777`.

The server refuses to start (exit code `1`) if the configuration is unusable:

- `projects.yaml` is missing, unparsable, or lists no projects
- a project has an empty or duplicate `id`
- `maxPeersPerSession` is outside `1–254`
- `peerTimeoutMs` is negative
- a project's API key environment variable is not set, or two projects share a key
- the UDP relay port cannot be bound

---

## Deployment

The server is a single Go binary with no external dependencies. Deploy it anywhere that accepts inbound **UDP** on the relay port (`7777`) and TCP on the HTTP port (`3000`), for example any VPS with Docker or Go. Many platform-as-a-service hosts only route HTTP/TCP; check UDP support before choosing one.

Run a single instance. Sessions live in memory, and a session's HTTP join and UDP traffic must reach the same process; restarting the server ends all sessions.

For a step-by-step example, see [Example: deploying to Fly.io](docs/deploy-fly.md).

### Docker

`projects.yaml` is baked into the image at build time. Build and run:

```bash
docker build -t openrelay .
docker run -p 3000:3000 -p 7777:7777/udp \
  -e EXAMPLE_GAME_API_KEY=your_secret_key \
  openrelay
```

Make sure to expose **both** the HTTP port (TCP) and the relay port (UDP).

### Behind a reverse proxy

If the HTTP API sits behind a reverse proxy or load balancer, every request appears to come from the proxy. Set `TRUSTED_IP_HEADER` to the name of the header your proxy uses to pass the original client IP, e.g. `TRUSTED_IP_HEADER=X-Real-IP` or `TRUSTED_IP_HEADER=X-Forwarded-For`. Without it, the relay takes the proxy's IP for every player's, so all of them share one rate limit and need an [address check](#address-check).

Only set it if your proxy **overwrites** that header with the IP it saw. If the proxy passes a client-sent value through, clients can forge their IP and bypass the rate limit and the address check. If the header holds a list (as `X-Forwarded-For` does), the relay uses the last entry, the one your proxy added. Requests without the header are rejected with `400`, so clients can't bypass the proxy and reach the relay directly. Request logs show the client IP from that header instead of the proxy's address.

---

## Environment Variables

| Variable         | Default   | Description                          |
| ---------------- | --------- | ------------------------------------ |
| `PORT_HTTP`      | `3000`    | HTTP signaling port                  |
| `PORT_UDP`       | `7777`    | UDP relay port                       |
| `UDP_BIND_HOST`  | _(empty)_ | UDP bind address; empty = all interfaces, IPv4 and IPv6 |
| `SESSION_TTL_MS` | `300000`  | Session expiry after inactivity (ms) |
| `PEER_TIMEOUT_MS`| `10000`   | Peer expiry after its last packet (ms) |
| `CLEANUP_INTERVAL_MS` | `300000` | How often expired sessions/peers are freed from memory (ms) |
| `RATE_LIMIT_PER_MIN` | `10` | Create, join and lookup requests per minute per client IP, shared (0 = off) |
| `TRUSTED_IP_HEADER` | _(empty)_ | Header your reverse proxy sets with the real client IP. Empty = use the TCP connection address. See [Address check](#address-check) |

---

## API

All endpoints require `Authorization: Bearer <apiKey>`.

### CORS

Every response carries `Access-Control-Allow-Origin: *`, and `OPTIONS` preflight requests get a
bare `204`. A browser-based client (a web build, or an Electron game's renderer process, which is
a real browser under the hood) needs this to read the response at all; a native client — curl,
Node, Unity, a terminal app — never enforces CORS in the first place, so this only matters to the
former. It is safe to leave permissive: the API key is what actually authorizes a request, not the
caller's origin, so there is nothing for a stricter origin policy to add.

### Rate limits

Create, join and lookup share one limit per client IP (`RATE_LIMIT_PER_MIN`, default 10 per minute). It stops password guessing on join, probing for session codes, and mass session creation. Requests over the limit get `429 Too Many Requests` with a `Retry-After` header. Unauthenticated requests count too, so a bad API key doesn't bypass the limit. Listing sessions and `/health` are not limited.

- The client IP is determined the same way as for the [address check](#address-check): the TCP address, or `TRUSTED_IP_HEADER` behind a proxy. Without the header, all clients behind a proxy share one limit.
- IPv6 clients are grouped by `/64`, since a single client usually controls a whole `/64`.
- Players behind the same public IP (LAN party, campus, carrier-grade NAT) share a limit. The default leaves room for that; raise it if many players join from one IP.
- Limits are per IP; an attacker with many IPs gets the limit on each of them.

### Request limits

- Request bodies over 4 KB are rejected with `413`.
- Clients must send headers within 5 s and the full request within 10 s; idle keep-alive connections are closed after 60 s.

### Create a session

```
POST /sessions
Content-Type: application/json
```

| Field        | Type                      | Required | Description                                                         |
| ------------ | ------------------------- | -------- | ------------------------------------------------------------------- |
| `code`       | string (6 chars)          | No       | Custom code, using A-Z and 2-9 except `I` and `O`; case-insensitive, returned in uppercase; server generates one if absent |
| `password`   | string (min 6 chars)      | No       | If set, joining requires the correct password. Omit for open access |
| `label`      | string (max 64 chars)     | No       | Human-readable name shown in the lobby                              |
| `visibility` | `"public"` \| `"private"` | No       | Default `"private"`. Public sessions appear in `GET /sessions`      |

Returns `409 Conflict` if the code is already in use, and `429 Too Many Requests` if the project has reached `maxSessions`.

Response:

```json
{
  "code": "K7WQ4M",
  "password": "m2qn8pzv",
  "sessionToken": 2947183621,
  "peerToken": "a1b2c3d4",
  "peerIndex": 1
}
```

`password` is the password the host sent, or `null` if none was set; the server never generates one. Without a password, anyone with the code can join. Share `code` and `password` with your players out-of-band. Use `sessionToken` and `peerToken` to connect to the UDP relay.

### Quick join

```
POST /quickjoin
Content-Type: application/json
```

| Field   | Type                  | Required | Description                                                      |
| ------- | --------------------- | -------- | ------------------------------------------------------------------ |
| `label` | string (max 64 chars) | No       | Human-readable name, used only if this call ends up creating a session |

Joins the **fullest** open public session for the project that still has a free slot and no
password — filling partly-full sessions before starting new ones, which generalizes to any peer
count — or creates a new public session if none has room. An empty session that is still lingering
(its peers all went silent but it has not yet hit `SESSION_TTL`) is the least-preferred target, so
it is reused rather than wasted only when nothing fuller exists. There is no way to ask for a
specific session; for that, use create and join with a code instead. Returns `429 Too Many
Requests` if the project has reached `maxSessions` and no open session was found to join.

Response:

```json
{
  "code": "K7WQ4M",
  "sessionToken": 2947183621,
  "peerToken": "a1b2c3d4",
  "peerIndex": 1,
  "peers": 1,
  "created": true
}
```

`peers` is how many live peers the session has now, including you: `1` means you are alone and
should wait for others to arrive; more means the session already has company. Decide whether to
wait or start from `peers`, not from `created` — `created` (also the `201` vs `200` status) only
says whether this call made the session, and joining a lingering empty session leaves you just as
alone (`peers` `1`) as creating a fresh one. The session is public and passwordless, so later
quick-join calls (yours or anyone else's) can find it.

### Join a session

```
POST /sessions/:code/join
Content-Type: application/json
```

| Field      | Type   | Required | Description                              |
| ---------- | ------ | -------- | ---------------------------------------- |
| `password` | string | No       | Required for password-protected sessions |

Response:

```json
{
  "sessionToken": 2947183621,
  "peerToken": "b2c3d4e5",
  "peerIndex": 2,
  "peers": 2
}
```

`peers` is how many live peers the session has now, including you — the same signal `quickjoin`
returns, so a client can tell whether it is alone or the session is ready to play.

### List public sessions

```
GET /sessions
```

Returns all visible sessions for the project.

```json
{
  "sessions": [
    {
      "code": "K7WQ4M",
      "label": "Friday night",
      "peers": 3,
      "maxPeers": 8,
      "passwordRequired": false
    }
  ]
}
```

`peers` reflects only live peers (seen within the last `PEER_TIMEOUT_MS`).

### Session lobby

```
GET /sessions/:code
```

Returns details and the active peer count for any session (public or private).

```json
{
  "code": "K7WQ4M",
  "label": "Friday night",
  "visibility": "public",
  "passwordRequired": false,
  "peers": 2
}
```

Only live peers appear in the count.

### Health check

```
GET /health
```

---

## UDP Packet Format

### Sending to the relay

Every packet sent to the relay must begin with a 9-byte header:

```
[0–3]  sessionToken    (uint32 BE)
[4–7]  peerToken       (4 bytes, from session response)
[8]    targetPeerIndex (uint8; 0 = the relay itself, 0xFF = broadcast to all peers)
[9…]   payload
```

Set `targetPeerIndex` to the recipient's `peerIndex` for unicast, `0xFF` to broadcast to all peers in the session, or `0` to send a command to the relay.

### Commands

A packet with `targetPeerIndex = 0` is for the relay and is never forwarded. The first byte of its payload is the command:

| Command | Name          | Payload after it | Effect |
|---------|---------------|------------------|--------|
| `0`     | heartbeat     | none             | Keeps the sender in the session while it has nothing else to send |
| `1`     | leave         | none             | Removes the sender and frees its slot. If no live peer is left, the session is deleted and its code becomes available |
| `2`     | address check | 8 bytes          | Answers an [address check](#address-check) |

A packet to target `0` with any other payload, or none, is dropped.

The relay sends commands too, in packets with `senderIndex = 0`. Address check is the only one. Ignore any command you don't know.

Peers are registered automatically on their first packet — no explicit handshake required.

### Address check

The relay only accepts a peer's packets from an IP it has verified. The IP of the HTTP request that created or joined the session counts as verified, so most clients are never checked. The port may change at any time. Loopback addresses count as the same IP, so `localhost`, `127.0.0.1` and `::1` can be mixed when testing on one machine.

When a peer's packets come from another IP (a VPN, HTTP over IPv6 and UDP over IPv4, a switch from Wi-Fi to mobile data), the relay drops them and sends this to the new address:

```
[0]    0            (from the relay)
[1]    2            (address check)
[2–9]  number       (8 random bytes)
```

To be accepted there, send the same number back with command `2`:

```
[0–8]   header with targetPeerIndex = 0
[9]     2
[10–17] number
```

From then on, that is the peer's only verified IP. Until then the other peers' packets keep going to the old address. If the check or the answer is lost, the relay sends the same number again after the peer's next packet. Packets without a payload are not answered.

This stops anyone from giving someone else's address as their own and using the relay to flood it: the number goes to that address, so they never see it. A client that doesn't answer still works as long as its IP is the one it joined from.

Packets are not encrypted. Someone who can read a player's traffic can copy the `peerToken` and answer the check from their own address.

### Peer liveness

- Send the first UDP packet right after creating or joining the session.
- After that, send something — game data or a heartbeat — more often than `PEER_TIMEOUT_MS` (e.g. a heartbeat every `PEER_TIMEOUT_MS / 3` while idle).
- When a peer is done, send a leave command, including when the player quits the game. Otherwise its slot stays taken until it expires, and quick join can send players to someone who is no longer there. The relay does not reply, so send it two or three times in case a packet is lost; repeats are ignored.
- A peer silent for longer than `PEER_TIMEOUT_MS` expires immediately: it stops receiving traffic, its packets are dropped, and its slot is freed. Expiry is final — rejoin via `POST /sessions/:code/join` to get a new `peerToken`.
- A session with no packets or joins for `SESSION_TTL_MS` expires the same way; its code becomes available again.
- A project's own `peerTimeoutMs` in `projects.yaml` overrides `PEER_TIMEOUT_MS` for its sessions, set once at creation. A fast-paced game sending state many times a second can safely use a much shorter timeout than the server-wide default, so a player who quit normally stops looking "present" almost immediately instead of lingering for up to `PEER_TIMEOUT_MS` — without affecting other projects on the same relay, such as a chat app where a quiet human is normal, not a dropped peer. Whatever value is used, the client must still send *something* more often than it, including while merely waiting in a lobby or otherwise not actively exchanging game data — an aggressive override is only safe if the client's own heartbeat cadence is safely shorter than it in every reachable state, not just during active gameplay.

Expired sessions and peers are ignored immediately; their memory is reclaimed by a background sweep every `CLEANUP_INTERVAL_MS` (default 5 minutes). The interval only affects memory, not behavior.

### Peer indices

A `peerIndex` is a slot in `1..maxPeersPerSession`, not a permanent identity. A joining peer gets the lowest free slot, so the slot of a peer that left or expired is reused by the next peer to join. The session creator gets slot `1`; if the host leaves or expires, slot `1` can be assigned to a later joiner.

### Receiving from the relay

Every packet from the relay starts with a 1-byte sender index:

```
[0]    senderIndex  (uint8; 0 = the relay itself)
[1…]   payload
```

Use `senderIndex` to map incoming packets to the correct peer. The session creator starts at `peerIndex 1` (see [Peer indices](#peer-indices)).

---

## Writing a client

A client library hides the relay from the game: one call to host, one to join, and the engine's own networking on top. It has to:

1. **Create or join a session** over HTTP and keep the `sessionToken`, `peerToken` and `peerIndex` from the response. See [API](#api).
2. **Send a heartbeat right away**, then at least every third of the peer timeout (about every 3 seconds with the default of 10) while nothing else is being sent. See [Peer liveness](#peer-liveness).
3. **Add the 9-byte header** to every packet it sends, with the recipient's `peerIndex` or `0xFF` as the target. See [Sending to the relay](#sending-to-the-relay).
4. **Strip the 1-byte sender index** from every packet it receives, and use it to tell peers apart. See [Receiving from the relay](#receiving-from-the-relay).
5. **Send a leave command** when the game leaves the session or closes. See [Commands](#commands).
6. **Answer address checks**, so players on a VPN or changing networks can play: when a packet from sender `0` starts with command `2`, send everything after the sender index back to target `0`. See [Address check](#address-check).

Things to know:

- The relay is plain UDP: packets can be lost, duplicated or reordered. Reliable messages have to come from the engine's transport or from the client.
- The relay does not announce when peers join or leave. Detect it from the traffic, or let the engine's transport do it.
- Packets from sender `0` are from the relay, not from a player. Don't pass them to the game.

[OpenRelay-Unity](https://github.com/fapoli/OpenRelay-Unity) is a working example. If you write a client, open a pull request to add it to [Clients](#clients).

---

## Development

```bash
go run ./cmd/openrelay    # Run directly
go build ./cmd/openrelay  # Compile binary
go test ./...             # Run tests
go vet ./...              # Static analysis
```

### Landing page

The project's web page is [`docs/index.html`](docs/index.html), a static page with no build step. Its font is in `docs/fonts`. Open it in a browser to preview it. To publish it with GitHub Pages, set the source to the `main` branch and the `/docs` folder. The image shown when the page is shared is `docs/preview.png`.

---

## License

MIT

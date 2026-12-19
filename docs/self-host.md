# Running your own

Four steps, each run from a container: read any address, run a host, make your
domain answer for a handle, and publish your own record. None of them needs
the multicast network: a host on its own is a complete deployment, and
readers verify whatever it serves.

Names are illustrative: the domain is `example.com`, the handle `alice`, and
the host `finger.example.com`.

```mermaid
flowchart LR
  U[Readers and publishers] -->|HTTPS| C[caddy]
  C -->|"/.well-known and manifest.json"| S[site directory]
  C -->|"/submit and /lookup"| H["host: overlay-engine, finger module"]
  H --> V[(store volume)]
  H -->|"merkle roots"| B["headers: bheaderd"]
  B -->|"headers, every one checked"| W[header sources]
  M[example.com manifest] -.->|names the host| C
  %% The last node is an invisible spacer in the rightmost rank: the rendered
  %% viewer places its zoom and pan controls over the bottom-right corner.
  H ~~~ pad
  pad["&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;"]:::pad
  classDef pad fill:none,stroke:none,color:transparent
```

## 1. Read

```console
$ docker run --rm -it -v bfinger:/home/nonroot/.bfinger \
    ghcr.io/lightwebinc/bfinger alice@example.com -ansi
```

The volume keeps the pin store, so a second lookup checks the key against the
one you accepted the first time. `woc:main` is the public WhatsOnChain API;
every header it answers is checked for proof of work (see
[configuration.md](configuration.md#header-sources)). The image is
`linux/amd64` and `linux/arm64`; release tarballs carry the binary for macOS
and Linux.

## 2. Run a host

The host to run is the Go host: [overlay-engine](https://github.com/lightwebinc/overlay-engine),
the Go overlay host, with this repository's Go module (`module/`) mounted,
and the header daemon `bheaderd` ([bheader](https://github.com/lightwebinc/bheader))
beside it ([deploy/engine](../deploy/engine)). It has no database and no
password; the engine keeps its own store on a named volume and reads merkle
roots from `bheaderd`, which checks every header it takes for its work. The
TypeScript host is frozen: bug fixes only ([below](#the-frozen-typescript-host)).

Each release publishes the image as `ghcr.io/lightwebinc/finger-host:<version>-engine`.
It never takes `latest`: run it by digest. On a server with Docker, ports 80
and 443 free, and a DNS name pointing at it:

```console
$ V=0.13.1
$ curl -fsSLO https://raw.githubusercontent.com/lightwebinc/bfinger/v$V/deploy/engine/compose.yaml
$ docker pull ghcr.io/lightwebinc/finger-host:$V-engine     # prints the digest
$ mkdir site
$ cat > .env <<'ENV'
HOST=finger.example.com
FINGER_HOST_IMAGE=ghcr.io/lightwebinc/finger-host@sha256:<the digest>
HEADER_SOURCES=bulk=https://bulk.example.net/blockheaders,chaintracks=https://headers.example.net/chaintracks/v2
ENV
$ docker compose up -d --wait
```

Create `site` first: a bind-mount directory that does not exist is created
owned by root, and step 3 could not write into it. To build the image
yourself instead, from a checkout:

```console
$ docker build -f deploy/engine/Dockerfile -t registry.example.com/finger-host:engine deploy/engine
$ docker push registry.example.com/finger-host:engine     # prints the digest
```

The image holds two commands, each built from its own release (the
Dockerfile's `ENGINE_VERSION` and `BHEADER_VERSION`). A published
`finger-host:<version>-engine` is this Dockerfile at that bfinger release;
the finger module inside is the one its overlay-engine release requires,
which can be older than `<version>`. The image says what it holds:

```console
$ docker image inspect --format '{{json .Config.Labels}}' registry.example.com/finger-host@sha256:<the digest>
{...,"io.github.lightwebinc.bheader.version":"v0.4.0","io.github.lightwebinc.overlay-engine.version":"v0.33.3",...}
$ docker compose logs host | grep 'finger module mounted'      # build="github.com/lightwebinc/bfinger v0.13.1"
```

Every service runs with no Linux capabilities (Caddy keeps the one that
binds ports 80 and 443) and `no-new-privileges`; `host` and `headers` also
have a read-only root file system.

| Service | What it is |
| --- | --- |
| `host` | overlay-engine with `OVERLAY_MODULES=finger`: admits records, answers lookups, checks every proof against `headers`. Healthy when `/readyz` answers |
| `headers` | `bheaderd`: takes block headers from `HEADER_SOURCES`, checks every one for its work, and answers the engine. Healthy once it has passed its release's last checkpoint; a first start reads the whole chain (seconds from a `bulk` source, minutes from a `chaintracks` or `woc` source alone) |
| `caddy` | TLS for `HOST` (certificate fetched on first start), the handle resolve endpoint, `manifest.json`, and CORS so a web page can read the host; it also lets only `SYNC_ALLOW` reach the two catch-up routes |

| Variable | Default | |
| --- | --- | --- |
| `HOST` | none, required | this server's DNS name; several, comma-separated, are allowed |
| `FINGER_HOST_IMAGE` | none, required | the image, by digest (`name@sha256:...`) |
| `HEADER_SOURCES` | none, required | comma-separated `kind=URL`: `bulk=` (static header files, read once at start), `chaintracks=` (the base of a service's chaintracks v2 routes, followed for as long as the host runs) `woc=` (the WhatsOnChain API for one network, `https://api.whatsonchain.com/v1/bsv/main`, spelled as the API spells its file URLs; followed as long as the host runs) and `teranode=` (a Teranode node's asset service, `http://node.example.net:8090/api/v1`; followed as long as the host runs). Name at least one followed source (`chaintracks`, `woc` or `teranode`), or the tip never moves; name several, run by different parties, so that none can stall the host by withholding |
| `NETWORK` | `main` | `main` or `test` |
| `SYNC_PEERS` | none | hosts to catch up from, `https://other-host.example.net` (origins, no path) |
| `SYNC_ALLOW` | none | the IPv4 addresses those hosts call from, space-separated (`192.0.2.10 198.51.100.7`): only they may list and fetch this host's objects |
| `STORE_CACHE_MB` | `64` | the index cache, sized for a 1 GiB server |

State is in four named volumes: `store` (the index and the BEEF files),
`backup` (checkpoints), `headers` (about 80 MB for mainnet) and `caddy`
(the certificate). `docker compose down -v` deletes them all.

### Catching up from another host

Catching up needs no trigger: with `SYNC_PEERS` set, the engine pulls what
it lacks from each peer once at start and every minute after, and each
object goes through the same admission as a submission. Each host names the
other in `SYNC_PEERS` and the other's address in `SYNC_ALLOW`.

**Peers must connect over IPv4.** Docker passes an inbound IPv6 connection
to Caddy through its own proxy, so Caddy sees Docker's bridge gateway
instead of the peer, and the peer is answered 403. That fails closed: a
peer reached only over IPv6 does not sync, and nothing is exposed. Give a
peer's name an A record (the engine calls out over IPv4 unless Docker's
network has IPv6), list only public IPv4 addresses in `SYNC_ALLOW`, and
never a private or gateway address, which would admit every IPv6 caller.

A backup is a checkpoint the engine writes while it runs (the route
answers inside the container only). It lands in the `backup` volume, apart
from the store, and is only a backup once it is off the server:

```console
$ docker compose exec host wget -q -O - --header 'Content-Type: application/json' \
    --post-data '{"name":"2026-01-31"}' http://127.0.0.1:8280/admin/checkpoint
$ docker compose cp host:/var/lib/overlay-engine-backup/2026-01-31 ./checkpoint-2026-01-31
$ tar -czf checkpoint-2026-01-31.tgz checkpoint-2026-01-31
$ scp checkpoint-2026-01-31.tgz backup.example.net:finger/       # anywhere that is not this server
```

A checkpoint copies every BEEF file, so remove old ones from the volume
(`docker compose exec host rm -r /var/lib/overlay-engine-backup/<name>`).
To restore, copy one back into the volume, stop `host`, and run
`overlay-engine store restore <dir> -yes` with the store's two URLs.

The frozen TypeScript host's records do not move by themselves: the two
hosts keep different stores. A new Go host fills from a peer, or the owner
re-sends with `bfinger publish -resume`.

### The frozen TypeScript host

The reference overlay host with the TypeScript module, MySQL and Caddy, in
the release's `compose.yaml`. It still runs, and takes bug fixes only.

On AWS, one CloudFormation stack builds the server and starts all of this:
[deploy/aws](../deploy/aws/README.md). Anywhere else, on a server with
Docker, ports 80 and 443 free, and a DNS name pointing at it:

```console
$ curl -fsSLO https://github.com/lightwebinc/bfinger/releases/latest/download/compose.yaml
$ mkdir site
$ HOST=finger.example.com docker compose up -d
```

Create `site` first: a bind-mount directory that does not exist is created
owned by root, and step 3 could not write into it. Every later `docker
compose` command (`logs`, `exec`, `down`) needs `HOST` too: `export` it, or
put `HOST=finger.example.com` in a `.env` file beside `compose.yaml`.

| Service | What it is |
| --- | --- |
| `host` | `ghcr.io/lightwebinc/finger-host`: the reference overlay host with `tm_finger` and `ls_finger` built in. It admits records, answers lookups, and checks every proof against its header source |
| `db` | MySQL 26, the host's storage, reachable only inside the project's network |
| `caddy` | TLS for `HOST` (certificate fetched on first start), the handle resolve endpoint, `manifest.json`, and CORS so a web page can read the host. `/admin/*` and `/metrics` answer 404 from outside |

Settings, all optional except `HOST`:

| Variable | Default | |
| --- | --- | --- |
| `HOST` | none | this server's DNS name; several, comma-separated, are allowed |
| `HEADERS` | `woc:main` | the host's header source; `chaintracks:https://headers.example.com/v2` for one you run |
| `NETWORK` | the source's own | `main`, `test` or `regtest` |
| `ADMIN_TOKEN` | random per start | bearer token for `/admin` |
| `SYNC_PEERS` | none | hosts to catch up from, `tm_finger=https://other-host.example.net` |
| `DB_PASSWORD` | a fixed internal value | the database is reachable only from the host container |
| `DB_BUFFER_POOL` | `128M` | MySQL's InnoDB buffer pool, sized for a 1 GiB host; raise it on a bigger one |
| `FINGER_HOST_IMAGE` | this release's `finger-host` (`latest` in the repository copy) | the image to run |

#### Catching up from another host (TypeScript)

A new host fills itself from an existing one with GASP. Name the peer in
`SYNC_PEERS`, set `ADMIN_TOKEN`, and trigger the sync from inside the
project (the host image has no curl):

```console
$ export HOST=finger.example.com ADMIN_TOKEN=change-me \
    SYNC_PEERS=tm_finger=https://other-host.example.net
$ docker compose up -d
$ docker compose exec host node -e 'fetch("http://localhost:8080/admin/startGASPSync",
    {method:"POST",headers:{authorization:"Bearer "+process.env.OVERLAY_ADMIN_TOKEN}})
    .then(async r=>console.log(r.status,await r.text()))'
200 {"status":"ok","topicsWithPeers":1,"peerFailures":0}
```

`"no-peers"` means `OVERLAY_SYNC_PEERS` did not reach the host. The peer sends
unspent outputs only: every carrier (carriers are never spent) and each
identity's current token, but no earlier token. Record history therefore does
move between hosts; only the spent tokens do not, and no reader needs them.
After the resulting `no-current` refusals settle, `ls_finger` rebuilds each
chain from its carriers without a restart (see
[host/README.md](../host/README.md#restore-and-catch-up)).

## 3. Make your domain answer

```console
$ docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/w" -w /w \
    ghcr.io/lightwebinc/bfinger domain-docs alice@example.com \
    -host https://finger.example.com -key 02abab…abab -out site
```

Run it beside `compose.yaml`. `-key` is the identity key `bfinger init`
printed (step 4; run `init` first if you have no identity yet). Without
`-key` the home's identity is used, but this container has no home mounted.
The command contacts nothing and writes two files into `site/`:

- `manifest.json`: serve it at `https://example.com/manifest.json`, from that
  host itself (a redirect to another host is not followed). It names
  `https://finger.example.com` for `ls_finger` and `tm_finger`, and the
  resolve endpoint under it.
- `.well-known/metanet-handles/by-handle/alice.json`: the resolve answer,
  which the stack serves from `./site`. If `example.com` itself points at the
  server, the stack serves `manifest.json` too: set
  `HOST="example.com, finger.example.com"`.

Run it once per handle into the same directory; the manifest keeps its other
fields and handles.

```mermaid
sequenceDiagram
  participant R as Reader
  participant D as example.com
  participant F as finger.example.com
  R->>D: GET /manifest.json
  D-->>R: resolve URL and ls_finger host
  R->>F: GET resolve with handle=alice
  F-->>R: identity key
  R->>F: POST /lookup to ls_finger
  F-->>R: token and carrier
  Note over R: checks signatures, pin and proofs against its own header source
```

Check from anywhere:

```console
$ bfinger alice@example.com -v
```

## 4. Publish

With your own host as the facade, publishing needs no node: transactions go to
the public arcade and proofs are read from WhatsOnChain unless you name your
own (`settle`, `chain`). Put the settings in `bfinger.env` (in a config file they are the same
keys in lower case without `BFINGER_`, see
[configuration.md](configuration.md#keys)):

```
BFINGER_FACADE=https://finger.example.com
BFINGER_PROOFS=async
BFINGER_HOST_ID=publisher-1
```

`FACADE` is the host's base URL (bfinger posts to its `/submit`); several,
comma-separated, put every object on each, which is how a record you publish
yourself lives on two hosts with no plane between them
([user guide](user-guide.md#7-asking-more-than-one-host)).
`BFINGER_SETTLE=arcade:https://arcade.example.com` names your own arcade, or
`arc:<url>` an ARC installation (`BFINGER_ARCADE_KEY` holds a bearer token if
it wants one). `PROOFS=async` returns once the network accepts a transaction and
collects the proof later, which is what a ten-minute block needs.
`HOST_ID` names this publisher for the home's lease, which refuses a second
host: each `docker run --rm` is a new container with a new host name, so the
lease needs a name that stays
([owner-flow.md](owner-flow.md#one-host-at-a-time)).

```console
$ alias bfinger='docker run --rm -it -v bfinger:/home/nonroot/.bfinger --env-file bfinger.env ghcr.io/lightwebinc/bfinger'
$ bfinger init
$ bfinger fund -txid 1111111111111111111111111111111111111111111111111111111111111111
$ bfinger create alice@example.com -set status=available -yes
```

`init` prints the identity key and the fund address. Pay the fund address
from any wallet; once that transaction is mined, `fund -txid` imports its
outputs to the fund address after checking its proof against the header
source. A wallet that hands over the payment as BEEF needs no wait:
`fund -beef -` reads it on standard input (run the container with `-i` and
without `-t`). The [user guide](user-guide.md#8-publishing-your-own) covers `status`,
`rotate` and the rest.

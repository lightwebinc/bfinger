# Quickstart

Three steps, each a few commands: read an address, publish your own, make
your domain answer for it. You need [Docker](https://docs.docker.com/get-docker/)
(or a [release binary](https://github.com/lightwebinc/bfinger/releases)) and,
for step 2, a small amount of BSV.

```mermaid
flowchart LR
  A["1. Read<br/>no setup"] --> B["2. Publish<br/>about 10,000 satoshis"]
  B --> C["3. Be findable<br/>a domain and a host"]
  %% The last node is an invisible spacer in the rightmost rank: the rendered
  %% viewer places its zoom and pan controls over the bottom-right corner.
  B ~~~ pad
  pad["&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;"]:::pad
  classDef pad fill:none,stroke:none,color:transparent
```

## 1. Read an address

```console
$ alias bfinger='docker run --rm -it -v bfinger:/home/nonroot/.bfinger \
    -e BFINGER_HOST_ID=quickstart ghcr.io/lightwebinc/bfinger'
$ bfinger 1bsv@lightweb.net -ansi
```

The first time, bfinger shows the address's identity key and fingerprint and
asks whether to trust it. Answer `y`: the key is pinned in the `bfinger`
volume, and every later answer must be signed by it (or by a key it
rotated to). The first line of the answer is what matters:

| First line | Meaning |
| --- | --- |
| `VERIFIED` | Signature, sequence, key and Bitcoin proof all checked |
| `VERIFIED-UNMINED` | All checked, but the latest update is not in a block yet |
| anything else (`REFUSED-...`, `NO-TOKEN`, ...) | Something did not check out, or there is no record; nothing from the host is printed as true |

The block headers come from `woc:main` (public WhatsOnChain) by default;
`-header-url` names another source. bfinger checks the proof of work of every header,
so the source cannot lie without mining a block. Other choices:
[header sources](docs/configuration.md#header-sources).

## 2. Publish your own

**Create an identity.**

```console
$ bfinger init
created /home/nonroot/.bfinger
identity key 02abab…abab
fingerprint  SHA256:…
fund address 1Abc…xyz
```

The identity lives in the `bfinger` volume. Back it up: it is your key.
`BFINGER_HOST_ID` names this home's user for its lease, which refuses a
second host: each `docker run --rm` is a new container with a new host
name, so keep the same value on every command
([one host at a time](docs/owner-flow.md#one-host-at-a-time)).

**Fund it.** Send a little BSV to the fund address. About 10,000 satoshis
(0.0001 BSV, a fraction of a cent) covers your first record and several
updates. Any wallet or exchange that can send BSV to an address works. If
you have no wallet yet, search for a **BRC-100 wallet**, the BSV standard
for wallets that apps can talk to:

- **BSV Desktop** for Windows, macOS and Linux: [desktop.bsvb.tech](https://desktop.bsvb.tech/)
- **BSV Browser** for phones: [browser.bsvb.tech](https://browser.bsvb.tech/)
- The standard itself: [BRC-100](https://github.com/bsv-blockchain/BRCs/blob/master/wallet/0100.md)

When the payment has one confirmation (usually about ten minutes; until then
`fund -txid` answers `not mined yet`), import it by its transaction id, which
your wallet shows:

```console
$ bfinger fund -txid 1111…1111
imported 1 output(s), 10000 sat, mined at height 912430; wallet 1 output(s), 10000 sat
```

bfinger checks the payment's proof against the headers before it counts it.
If your wallet hands you the payment as BEEF (a file, binary or hex), import
that instead: it needs no lookup and no wait for the block. The container
reads it on standard input, so run it with `-i` and without `-t`:

```console
$ docker run --rm -i -v bfinger:/home/nonroot/.bfinger \
    -e BFINGER_HOST_ID=quickstart ghcr.io/lightwebinc/bfinger fund -beef - < payment.beef
```

An unmined payment is held until a later command collects its proof.

**Point it at a host and publish.** Records are kept by overlay hosts:
servers that admit transactions for a topic and answer questions about
them. bfinger's topic is `tm_finger`, and the host you publish to is your
*facade*. Use any host that carries `tm_finger`, or your own (with none
yet, do step 3 first and come back). No node is needed: the mined part goes
to miners through GorillaPool's public arcade, and proofs are read from
WhatsOnChain and checked against your headers. Both are settings
(`settle`, `chain`) you can point at your own node:

```console
$ alias bfinger='docker run --rm -it -v bfinger:/home/nonroot/.bfinger \
    -e BFINGER_FACADE=https://finger.example.com \
    -e BFINGER_PROOFS=async \
    -e BFINGER_HOST_ID=quickstart \
    ghcr.io/lightwebinc/bfinger'
$ bfinger create alice@example.com -set status="hello, world" -yes
$ bfinger status "back soon" -yes
```

Neither command sends anything without `-yes`; leave it off to see what
would be built.
`proofs = async` returns as soon as the network accepts the update; the
proof is collected by your next update (or `bfinger publish -resume`).

Anyone can now read you by key:
`bfinger -host https://finger.example.com 02abab…abab`.

## 3. Make your domain answer

For `alice@example.com` to work by name, `example.com` publishes two small
documents and a host serves your record. On a server with Docker and a DNS
name:

```console
$ curl -fsSLO https://github.com/lightwebinc/bfinger/releases/latest/download/compose.yaml
$ docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/w" -w /w ghcr.io/lightwebinc/bfinger \
    domain-docs alice@example.com -host https://finger.example.com -key 02abab…abab -out site
$ HOST=finger.example.com docker compose up -d
```

`-key` is the identity key `init` printed. The stack serves the resolve
answer from `site/`; copy `site/manifest.json` to
`https://example.com/manifest.json` (details in
[docs/self-host.md](docs/self-host.md)). If `example.com` already serves a
`manifest.json`, put a copy of it in `site/` before running `domain-docs`:
it keeps every other field and adds bfinger's. Then check:

```console
$ bfinger alice@example.com -v
```

## Next

- [docs/user-guide.md](docs/user-guide.md): everything a reader and a publisher can do
- [docs/self-host.md](docs/self-host.md): running hosts, catching up from peers
- [docs/examples.md](docs/examples.md): a working example for every command,
  starting with live mainnet commands, testnet, and a local regtest sandbox
- Stuck? `bfinger doctor` reports your identity, wallet, header source, chain view, facade, settlement leg and fee.

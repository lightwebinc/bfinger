# bfinger user guide

How to read addresses and publish your own. New here? Start with
[QUICKSTART.md](../QUICKSTART.md). Hosts and domains are in
[docs/self-host.md](self-host.md), every setting and default in
[docs/configuration.md](configuration.md), a worked run of every command in
[docs/examples.md](examples.md), and the normative reference in
[docs/committed-record.md](committed-record.md). Every key, txid, address and
hostname below is illustrative.

## 1. What this is

`bfinger alice@example.com` answers one question: what does that address
currently claim about itself? The claim is a small record its owner published:
a status line, a plan, whatever fields they chose. HTTPS proves you reached
the right server, not that it told the truth. Here the host hands over the
record with a Bitcoin proof, and your copy of the tool checks it: the proof
against block headers *you* fetched, the signatures, and the identity key
against the one you saw last time. A lying host gets a refusal, never a wrong
answer. Sections 2 to 7 cover reading, 8 to 10 publishing, with one binary.

## 2. Install

- **Release tarball**: `bfinger_<version>_<os>_<arch>.tar.gz` for
  `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, with
  `SHA256SUMS`. The license files travel inside the tarball.
- **Container image**: `ghcr.io/lightwebinc/bfinger:<tag>`, distroless,
  `nonroot`, `linux/amd64` and `linux/arm64`.
- **With Go** (1.27.2 or later):
  `go install github.com/lightwebinc/bfinger/cmd/bfinger@latest`, or
  `go build ./cmd/bfinger` in a clone. The direct dependencies are go-sdk
  and `github.com/lightwebinc/bcommon`, plus bbox and borg for the two
  features that use them (an office, a group), all pinned.

`bfinger -version` prints the stamped version and answers even when the config
file is malformed; the `version` subcommand does not.

### Running in a container

The entrypoint is the binary. Mount a named volume at
`/home/nonroot/.bfinger`: it holds the pin store and, for a publisher, the
identity. Keep credentials in an env file, not on the command line:

```console
$ cat bfinger.env
BFINGER_FACADE=https://finger.example.com
BFINGER_WOC_KEY=change-me
BFINGER_HOST_ID=publisher-1
$ alias bfinger='docker run --rm -i -t --env-file bfinger.env \
    -v bfinger-state:/home/nonroot/.bfinger ghcr.io/lightwebinc/bfinger:<tag>'
$ bfinger alice@example.com
```

`-i -t` gives the first-contact prompt a terminal; in a script drop them and
pass `-yes`. `BFINGER_HOST_ID` gives the home's lease an identity that
outlives each container ([owner-flow.md](owner-flow.md#one-host-at-a-time)). Bind mounts, addresses seen from inside the container and
`wallet = wire`: [configuration.md](configuration.md#in-a-container).

## 3. Configuration

### The header source

`header_url` (`-header-url`) is where this reader gets the block headers it
checks proofs against. It defaults to the public WhatsOnChain service on the
network (`woc:main` on mainnet, `woc:test` on testnet); an explicit value
always wins. Headers never come from whoever answered the lookup, and every
header must carry its proof of work. Regtest has no default; without one a
regtest lookup stops at exit 2, before any network call:

```console
$ BFINGER_NETWORK=regtest bfinger -config /dev/null alice@example.com
bfinger: no -header-url configured; VERIFIED needs a header source and regtest has no default (set -header-url to your chain's header source)
```

Sources are `woc:main` or `woc:test` (public WhatsOnChain),
`chaintracks:https://host/v2`, or a bridge's `/v1` URL; headers from the first
two are proof-of-work checked, so lying about a root costs a mined block.
`network` (`main` by default, `test`, `regtest`) must match a `woc:` source.
The table and the checks: [configuration.md](configuration.md#header-sources).

### The config file and precedence

One `key = value` per line, `#` for a comment line, nothing else. It is found
at `-config`, else `$BFINGER_HOME/config`, else
`$XDG_CONFIG_HOME/bfinger/config`, else `~/.bfinger/config`. Flags beat the
environment (`BFINGER_` plus the uppercased key), which beats the file, which
beats the default. The thirty-five keys are in
[configuration.md](configuration.md#keys). What trips people up:

- **A misspelt key is fatal** (exit 2) for every command except `-version`,
  `-h` and `help`:
  `bfinger: /home/alice/.bfinger/config: config: unknown key: line 1: "hots"`.
- **Empty values.** An empty environment variable or flag is unset. An empty
  value in the file is applied: `timeout =` and `quorum =` exit 2, and
  `home =` moves the home to the working directory.
- **`-home` does not move the config file**, and overrides a `known_keys`
  line; `quorum = 0` exits 2 while `-quorum 0` is ignored. Details:
  [configuration.md](configuration.md#the-config-file).

`bfinger doctor` shows what all this resolved to: identity, wallet, publishing
state, pin store, header source, node (when one is configured), chain view,
facade, settlement leg, fee policy and journal. It contacts the header source,
the node, an `arcade:` or `arc:` leg, a live fee policy and a wire wallet, and
exits 0 whatever it finds, so never branch a script on it.

## 4. Your first lookup

`bfinger alice@example.com` runs the chain below. To
try it on a live mainnet address now:

```console
$ bfinger 1bsv@lightweb.net
```

**Where flags go.** Global flags (`-config`, `-home`, `-host`, `-header-url`,
`-known-keys`, `-quorum`, `-private-hosts`, `-timeout`, `-json`, `-v`, `-version`
and the rest of [the list](configuration.md#global-flags)) go before the
address or command word. Reader flags work on either side of the address, for
a lookup and for `verify`: `bfinger -l alice@example.com` equals
`bfinger alice@example.com -l`. So do the flags of `create`, `status`,
`rotate`, `pay`, `domain-docs`, `keys trust` and `keys forget`. `keys trust`
and `keys forget` reject `-json` and `-v`; `keys list` and `keys verify`
ignore anything after them.

```mermaid
flowchart LR
  A["bfinger alice@example.com"] --> B["GET https://example.com/manifest.json"]
  B --> D["resolve endpoint gives the identity key"]
  B --> E["ls_finger base URL, unless host is set"]
  D --> F["POST base/lookup"]
  E --> F
  F --> G["token, carrier, previous carrier"]
  G --> H["verify, then the pin"]
  I["header source"] --> H
  H --> J["POST base/lookup for each linked store"]
  J --> K["VERIFIED, or a refusal code"]
  %% The last node is an invisible spacer in the rightmost rank: the rendered
  %% viewer places its zoom and pan controls over the bottom-right corner.
  J ~~~ pad
  pad["&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;"]:::pad
  classDef pad fill:none,stroke:none,color:transparent
```

A run contacts the domain's manifest, the resolve endpoint it names (or
`https://<domain>/.well-known/metanet-handles/resolve`), the overlay host, the
header source, and DNS. Nothing else. The manifest and the resolve endpoint
are reached at public addresses only: a name comes from someone else, and
must not point the reader at a host inside your own network. For a domain
served at a private address (a lab, an intranet) set `private_hosts = true`
or pass `-private-hosts`. An address in place of a domain
(`alice@10.0.0.1`) is not a name; look up by identity key with `-host`.

### First contact

With no pin yet, the tool shows what it would write, on standard error:

```
first contact with alice@example.com
  identity key 02abababababababababababababababababababababababababababababababab
  fingerprint  SHA256:kVNODzs2PyEhJazOPW/nmZaSMToyMRIs3xbY5okYKHQ
  answered by  192.0.2.10:443, sequence 7, mined=true
Trust this key? [y/N]
```

`y` or `yes`, in any case, accepts; anything else writes nothing and exits 1
with `REFUSED-KEY`. Accepting without the fingerprint from elsewhere trusts
the first answer, like SSH; with it, compare, or use `keys trust` (section 6).
In a script pass `-yes`: a stdin that is not a terminal declines with
`not a terminal and no -yes given: refusing to pin on first contact`, and
`< /dev/null` prompts, reads end-of-file and declines. Both exit 1.

### The result

```
alice@example.com
  VERIFIED   signature, sequence 7 (update), proof at height 912430
  key        02abab…abab  (pinned 2026-04-11)
  plan       shipping 2.0
  status     available
```

- The address is normalized: lowercased, `acct:` or a leading `@` stripped, a
  `+tag` removed, so `alice+work@` and `alice+home@` share one pin.
- `VERIFIED` is the outcome token (section 5). `sequence 7 (update)` is the
  record's sequence and kind (`create`, `update`, `rotate`, `retire`).
  `proof at height N` means your header source confirmed the proof; the
  alternative is `unmined`.
- `(pinned <date>)` is when the pin was first recorded. A new pin reads
  `(pinned <date> (first contact))`, a rotation `(rotated today)`, and a run
  that wrote no pin (a refusal, or a verified `retire`)
  `(pinned <first date>, unchanged)`.
- A rotation record adds `successor rotated to <key>`. Then come the body
  fields, sorted, and each linked store's content under its name, or
  `<name> <CODE> <reason>` for a store that did not verify.

Control characters and escape sequences from a record never reach your
terminal (except color under `-ansi`), and each value is bounded at 200 lines
and 512 columns, a cut value ending in `[truncated]`.

`-l` adds the full key, `fp`, `token`, `carrier`, `previous`, `window` (a zero
bound reads `unbounded`; the line is dropped when both are zero), a
`store <name> carrier <txid>` or `store <name> manifest <txid>, N member(s)`
line per store, a `link` line per link with whether it is two-sided, a `ref`
line per reference, and `host` with every host that agreed.

### Other shapes of the same answer

- **`-json`**: one object with a stable schema; it wins over `-field`. `mined`
  and `window` are always present, `stores[]` carries each store's `code` and
  full, unbounded `body`, and `steps[]` uses capitalized names
  (`.steps[].Name`). Every field: [examples.md](examples.md).
- **`-field plan`**: one body field, or the store of that name, bounded like
  the plain rendering. It prints only when the record verified; a refused
  record prints nothing and exits 1. A store that did not verify prints
  `<CODE> <reason>` in place of its content, with exit 0 because the record
  verified: check the first word, or use `-json`. Under `verify` an unmined
  answer prints the value and exits 1.
- **`-ansi`**: lets a record's SGR color through, re-checked rather than
  copied, and every colored value ends with a reset. `NO_COLOR` and `TERM`
  are not consulted: bfinger adds no color of its own. `-json` escapes
  everything.
- **`-ascii`**: record values print characters above 7 bits as `?`. It is the
  default when the first of `LC_ALL`, `LC_CTYPE`, `LANG` that is set names no
  UTF-8 encoding; with none set the locale counts as UTF-8.
- **`-v`**: the trace and per-check verdicts on standard error (`verify`
  always prints them).
- **`-watch`**: polls every `-interval` (15s) and prints each change after a
  UTC timestamp. Every poll is a full verification and pin check; a failed
  poll prints `watch: <error>` and polling continues. `-once` exits after the
  first *change*, with that answer's exit status as a single lookup would
  give it; an interrupt exits 0 whatever was seen. `verify` ignores `-watch`.

## 5. What VERIFIED actually means

```mermaid
flowchart TD
  A["answer is an output-list"] --> Q["every host in the quorum agrees byte for byte"]
  Q --> B["exactly one current state token"]
  B --> C["token proof against your header source"]
  C --> D["carrier served, proven through its funding parent"]
  D --> E["derived keys match, both signatures verify"]
  E --> R["identity is the key the domain resolved"]
  R --> F["the pin"]
  F --> G["sequence advances, previous carrier, witness"]
  G --> H["validity window is open"]
  H --> I["VERIFIED"]
  %% The last node is an invisible spacer in the rightmost rank: the rendered
  %% viewer places its zoom and pan controls over the bottom-right corner.
  H ~~~ pad
  pad["&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;"]:::pad
  classDef pad fill:none,stroke:none,color:transparent
```

A non-`output-list` answer exits 2: it made no claim that could be false.
Signatures are checked *before* the pin, so the reader never decides who
should have signed and then looks for a match. The pin catches the host
itself; sequence and witness catch a record inserted by someone holding the
key but not the state. The window allows two minutes of clock skew.

Linked stores are checked only after the record verifies, each with its own
code; a failed store does not fail the record. `VERIFIED-UNMINED` is every
check passing before the token has a proof. It is normally seen only from
publishers using `proofs = async`, and lasts until they re-publish with the
proof (section 8), which can be well after the block.

A killed identity reads as `NO-TOKEN` from a host that honors the kill. SPV
cannot show that an output is unspent, so a reader that does not trust its
host to have honored it adds `-kill-check`: your own node (`asset`, or the
`asset:` entries of `chain`; never a public index, since the question names
whose record you are reading) is asked whether the carrier's funding output
was spent by a mined transaction other than the carrier. That is the owner's
kill, `REFUSED-KILLED`, and the record's content is not reported. The
spender is fetched and must spend that output, and its proof must verify
against your headers. A spend not mined yet prints a warning on standard
error and does not refuse, and a node that cannot answer is a transport failure (exit
2). With no node configured, `-kill-check` is a usage error.

### The refusal vocabulary

| Code | What it means | What to do |
| --- | --- | --- |
| `VERIFIED` | Every check passed against a mined proof. | Nothing. |
| `VERIFIED-UNMINED` | Every check passed; no proof yet. | Wait, or ask the owner to run `publish -resume`. Exits 1 under `verify`. |
| `RECORD-PENDING` | The token verified; the carrier it commits to has not reached this host. | Wait, or ask another host. |
| `NO-TOKEN` | Nothing for this identity, or only carriers. For a store: no such carrier, or committed to but not linked. | Correct for a killed identity. Otherwise check the key and host. |
| `REFUSED-DECODE` | Something did not parse, an output is neither token nor carrier, or a token's input script or ancestry fails. | Suspect the host or a version skew. |
| `REFUSED-UNLOCKING` | The carrier's input is not one canonical signature push (a high-S or re-encoded signature, an extra push). | A re-encoded copy of a carrier; the owner's own tool never writes one. Do not trust it. |
| `REFUSED-KEY-DERIVE` | A locking key is not derived from the record's identity. | Do not trust it. |
| `REFUSED-SIG` | A signature fails, or a carrier input does not satisfy its funding output. | Do not trust it. Tell the host operator. |
| `REFUSED-KEY` | The key is not the one the domain resolved; or not the pinned one with no followable rotation; or the previous record names another identity; or first contact was declined (no terminal and no `-yes` included). | Check out of band. After a rotation the domain must name the new key. |
| `REFUSED-SEQ` | The sequence rolled back below the pin, or skipped. | Do not trust it. |
| `REFUSED-FORK` | Two current tokens, or the quorum's hosts disagreed. | Alert the operator. |
| `REFUSED-EXPIRED` | The validity window is not open. | Ask the owner to republish. |
| `REFUSED-BUMP` | A proof is not in your header source. | Usually your source is behind. Check `doctor`. |
| `REFUSED-COMMIT` | The previous carrier was not served. For a store: the answered carrier, manifest or a member's size does not match the commitment. | Record: ask another host. Store: do not trust it. |
| `REFUSED-WITNESS` | The witness does not hash to the previous commitment. | Do not trust it. |
| `REFUSED-MINEABLE` | The carrier could reach the chain. | Do not trust it. |
| `REFUSED-RETIRED` | Your pin store says this address was retired. | Correct. |
| `REFUSED-KILLED` | Only with `-kill-check`: your own node shows the carrier's funding output spent by a mined transaction, the owner's kill. The host should have stopped serving it. | Correct for a killed identity. Tell the host operator. |
| `UNSUPPORTED` | A store only: a feature this build lacks. The record verified. | Upgrade the reader. |
| `ERROR` | A store only: its fetch failed, the header source did not answer for it, or it exceeds the run's 16 MiB fetch budget. | Try again later. |

When the reader cannot decide about the record itself, typically because the
header source did not answer, the run is a transport failure (exit 2), never a
printed `ERROR`.

### Exit codes

| Code | Meaning |
| --- | --- |
| 0 | The record verified, or the command did what it was asked. |
| 1 | Refused or not found; the printed token says which. |
| 2 | Usage error, configuration error, or transport failure. |

A refusal exits 1 and a transport failure 2, so a script can tell a forgery
from an outage; `keys verify` is the exception, exiting 1 on any drift, an
unreachable address included. The status is the record's verdict: a verified
record exits 0 even when a store did not verify, so check `stores[].code` when
stores matter. A refusal prints nothing to standard error unless `-v` is given
or the command is `verify`.

`-accept-unmined` is true for a lookup and false for `verify`, so a fresh
unmined answer exits 0 under one and 1 under the other. To make a lookup
strict, write `-accept-unmined=false`, with the equals sign.

## 6. Key pinning

The pin asks whether the key an answer is signed by is the key this reader saw
last time.

```mermaid
stateDiagram-v2
  [*] --> unpinned
  unpinned --> pinned: first contact accepted
  pinned --> pinned: sequence advances, or rotation signed by the pinned key
  pinned --> refusing: verified retire record
  pinned --> unpinned: keys forget
  refusing --> unpinned: keys forget
```

A key change without a followable rotation is a refusal that writes nothing:
the store is only written after a pass. Unmined answers never advance the
pinned sequence.

- **Rotation.** The owner publishes a `rotate` record, signed by the current
  key, naming the successor. A reader that verifies the successor's first
  record re-pins, and the old key becomes an `@rotated-from` line. A reader
  follows a rotation only while it is the record immediately before the
  current one; one that first looks after a further transition refuses with
  `REFUSED-KEY` and must re-pin out of band (`keys trust -force`).
- **A rotation signed by the new key is not a rotation**: it is the claim
  under question. An `@rotated-from` line never satisfies a pin.
- **Retired is terminal**: every later answer that reaches the pin check is
  `REFUSED-RETIRED`. After a `kill` the host answers nothing (`NO-TOKEN`).

- **`keys list`** prints the store, one line per pin.
- **`keys trust alice@example.com -key <hex> [-fingerprint SHA256:...]`** pins
  a key you already have, with no network round trip. `-fingerprint` makes it
  refuse (exit 1) unless the key matches, which turns a fingerprint read to
  you over the phone into a checked pin. An existing or retired pin needs
  `-force`.
- **`keys forget alice@example.com [-all]`** removes the pin in force and
  keeps the rotation history, which explains a later first contact; `-all`
  removes that too.
- **`keys verify`** re-reads every active pin and writes nothing. A rotation
  reports `ROTATED to 03ababababab (run a lookup to re-pin)`. Any rotation,
  retirement, refusal or unreachable address exits 1; an advance in sequence
  does not. It runs the whole reader chain per pin, so it contacts many
  domains.

The store is `~/.bfinger/known_keys`, 0600 in a 0700 directory:

```
alice@example.com secp256k1 02ab…ab seq=7 first=2026-04-11T09:02:11Z last=2026-09-24T18:40:03Z fp=SHA256:kVNODzs2PyEhJazOPW/nmZaSMToyMRIs3xbY5okYKHQ
@rotated-from bob@example.com secp256k1 03ab…ab until_seq=4 at=2026-08-02T11:15:00Z
@retired carol@example.com secp256k1 02ab…ab at=2026-09-01T00:00:00Z fp=SHA256:kVNODzs2PyEhJazOPW/nmZaSMToyMRIs3xbY5okYKHQ
```

(keys shortened here; the file holds all 66 hex characters). The grammar is
described in [docs/known-keys.md](known-keys.md) and implemented by bcommon's
`knownkeys` package. The store fails closed: a malformed line, an unknown
field, a bad key or two active pins for one address makes **every** command
that loads it exit 2, naming the line
(`known_keys line 3: alice@example.com already has an active pin at line 2; ...`),
because skipping it would quietly return that address to first-contact trust.
A group- or world-writable file is refused for the same reason.

## 7. Asking more than one host

Every overlay host is a replica, so asking two is about *seeing a
disagreement*, not getting a better answer. `-quorum N` asks until N of the
addresses the host's name resolves to have answered, and requires the answers
to agree byte for byte; a difference is `REFUSED-FORK`, exit 1, never a
majority pick. Too few addresses stops the run:
`quorum 2 exceeds the 1 host(s) the name resolves to`. A host a few seconds
behind answers fewer outputs, so differing counts are asked again up to four
times, three seconds apart; equal counts with different bytes are a fork at
once. The worst case adds twelve seconds plus four more rounds of requests,
each bounded by `-timeout`.

The replica set lives in DNS ([docs/host-selection.md](host-selection.md)). An
identity can also be read by key, with no domain, and `-host` (or `host` in
the config) is then required:
`bfinger -host https://finger.example.com 02abab…abab`.

**Two hosts you do not run.** A host may decline you, rate-limit you, charge
or delete, so a record that matters should live on at least two hosts run by
different people. Publish to both: `facade` takes several base URLs separated
by commas (`facade = https://finger.example.com, https://finger.example.net`),
each object goes to every one, and a facade that missed an object is named on
stderr while the others still count it published;
`publish -resume -facade URL` seeds it later. Your manifest names one of
them for `ls_finger` (a manifest names one base URL per service); a reader
reaches the other with `-host`, and comparing the two answers is how a fork
between them shows. `-quorum 2` makes that comparison for you when the hosts
answer under one name (several A or AAAA records), which needs both operators
to serve that name; with two independent names, ask each. Hosts can also fill each other by
GASP ([self-host.md](self-host.md#catching-up-from-another-host)), but that is
their operators' setting, not yours: publishing to each yourself is what does
not depend on them.

## 8. Publishing your own

**Standing warning.** `create`, `status`, `rotate`, `retire`, `kill`, `pay`,
`grant` and `deliver` spend real funds. None sends anything without `-yes`: the transition is built,
`no -yes given: building only, sending nothing` is printed, and it is
discarded. Under `funding = wallet` a missing `-yes`, or `-dry-run`, is
refused instead (exit 2), because a wallet broadcasts what it signs. `init`, `fund -txid`, `fund -beef`,
`doctor`, `receive`, `publish -resume`, `serve-wallet`, `domain-docs`, `open`,
`inbox` and `grant -release-only` spend nothing. `fund` without `-txid` or `-beef` mines coinbase on your own node at
once (coinbase: only on a regtest chain you run, for development and tests).

**What publishing needs**, beyond `header_url`: `facade` (an overlay submit
endpoint; a host's own `/submit` works) and coin in the wallet. **No node is
needed.** On mainnet and testnet the chain tip comes from the header source,
transactions and proofs from WhatsOnChain (`chain`), and the broadcast goes to
GorillaPool's public arcade (`settle`). Install, `init`, pay the fund address
from your wallet (or hand over its BEEF), `fund`, publish. That is the setup
[QUICKSTART.md](../QUICKSTART.md) uses:

```
header_url = woc:main
facade     = https://finger.example.com
```

Every backend is a setting, and a node of your own is the stronger choice:
`chain = asset:<url>` reads from it, and `settle = rpc:<url>` broadcasts
through it. `settle` also takes your own arcade (`arcade:<url>`), an ARC
installation (`arc:<url>`) or bare-EF ingress (`tcp:<host:port>`); the
tables are in [configuration.md](configuration.md#chain-views).

**What it costs.** bfinger pays miners the network's rate, 100 satoshis per
1,000 bytes, with a 100 satoshi floor per transaction. An update's token
transaction is under 1,000 bytes, so an update pays the 100 satoshi floor; the
first record also mines a funding tree holding one funding output for each of
the next 16 carriers. About 10,000 satoshis covers the first record and many
updates. Nothing is charged for a lookup. `fee_rate`, `fee_floor` and
`fee_source = arc` (the broadcaster's live policy) change it:
[configuration.md](configuration.md#miner-fees).

**Testnet.** Set `network = test` (`header_url` follows: `woc:test`); the chain view
and the broadcaster follow (`woc:test`, `arcade:test`). `init` then prints a
testnet fund address, and `fund -txid` reads the payment from WhatsOnChain's
testnet API. No public host carries `tm_finger` on testnet, so run one with
`HEADERS=woc:test` ([self-host.md](self-host.md)) and use it as both `facade`
and `-host`.

```mermaid
sequenceDiagram
    participant Pub as Publisher
    participant Settle as Settlement leg
    participant Facade as Submit facade
    participant Host as Overlay host
    participant Rdr as Reader
    Pub->>Settle: funding tree, when a new one is minted
    Pub->>Facade: funding tree BEEF
    Pub->>Settle: token
    Settle-->>Pub: accepted, then its proof
    Pub->>Facade: store carriers, carrier, then token
    Facade->>Host: admitted to topic tm_finger
    Rdr->>Host: lookup by identity key
    Host-->>Rdr: token, carrier, previous carrier
    Rdr-->>Rdr: check against the header source
```

The carrier goes only to the facade: it must never be mined.

### Getting started

```console
$ bfinger init
created /home/alice/.bfinger
identity key 02abababababababababababababababababababababababababababababababab
fingerprint  SHA256:kVNODzs2PyEhJazOPW/nmZaSMToyMRIs3xbY5okYKHQ
fund address <base58 address>
```

`init` never overwrites an identity; run again, it prints the existing one.
Files are 0600, a directory it creates 0700. Under
`wallet = wire` the key is the wallet's, there is no `identity.json`, and
`init` prints `created <home> for the wire wallet at <url>`. File layout:
[docs/owner-flow.md](owner-flow.md).

One command at a time spends from a home or writes it; a second is refused
(exit 2) until the first ends. Lookups and `doctor` are not held up. A home
is used from one host at a time: its lease names the host, a command on
another host is refused, and `-take-lease` moves it once the old host has
stopped using it ([owner-flow.md](owner-flow.md#one-host-at-a-time)). A
backup restored on another host moves the same way.

### Backing up your home

The home is the one part of an identity the network cannot rebuild:
`identity.json` is the identity, `wallet.json` the coin, and `state.json`
holds the witness, the one secret that is not a key. Every transition
reveals the witness the record before it committed to and makes a new one,
so **copy the home after every transition**, not once. A copy taken before
the latest transition holds a witness that is already public: restored, it
can never publish again, and the identity is frozen at its last record.

```console
$ cp -a ~/.bfinger /media/backup/bfinger-home
$ bfinger doctor -backed-up
backup      recorded at seq 7, 2026-01-01T12:00:00Z
```

`doctor -backed-up` records which witness the copy holds (a hash of it, never
the witness). From then on `doctor` says `backup current` while the copy holds
the current witness, and `backup STALE` once a transition has moved on; with
nothing recorded it prints the home path and sequence to copy. Each transition
ends by reminding you on stderr. Keep the copy as private as the home itself:
it holds the key.

What a copy that is stale, or lost, still lets you do: with the key alone you
can retract every record (`kill -recover`, under
[Retiring and killing](#retiring-and-killing)). It cannot let you publish
again; that takes the current witness.

### Putting coin in the wallet

```mermaid
flowchart LR
  W["any BSV wallet or exchange"] -->|"send to the fund address"| T["mined transaction"]
  T -->|"bfinger fund -txid"| H["coin in this home"]
  W -->|"the payment's BEEF: bfinger fund -beef"| H
  P["another bfinger user"] -->|"pay, then receive the notice"| H
  N["regtest node you run (development only)"] -->|"bfinger fund -blocks 101 (coinbase)"| H
  %% The last node is an invisible spacer in the rightmost rank: the rendered
  %% viewer places its zoom and pan controls over the bottom-right corner.
  T ~~~ pad
  pad["&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;"]:::pad
  classDef pad fill:none,stroke:none,color:transparent
```

**From any wallet.** Send BSV to the fund address `init` printed and, once it
is mined, import it:

```console
$ bfinger fund -txid 1111111111111111111111111111111111111111111111111111111111111111
imported 1 output(s), 10000 sat, mined at height 912430; wallet 1 output(s), 10000 sat
```

This imports the transaction's outputs that pay the fund address, after
verifying its proof against your header source. The transaction comes from
the chain view: WhatsOnChain by default, your node with `chain = asset:<url>`.
An unmined transaction is refused (`not mined yet`), a repeat says
`already imported`, and one paying nothing to this home is refused.

**From a wallet that hands over BEEF.** A wallet that gives you the payment
as BEEF (binary or hex) needs no lookup at all, and no wait for the block:

```console
$ bfinger fund -beef payment.beef
imported 1 output(s), 10000 sat, not mined yet: held until its proof is collected by a later command; wallet 1 output(s), 10000 sat
```

A mined payment's proof is checked against your header source. One not mined
yet is taken when every transaction it spends carries a proof your header
source holds and it verifies against them; its coin is held until a later
command collects its proof, then spent like any other. `-unmined refuse`, or
`fund_unmined = refuse`, takes only a mined payment. `-beef -` reads standard
input.

No wallet yet? BRC-100 wallets such as BSV Desktop or BSV Browser can send to
the fund address. To sign with a wallet instead of the home's key file, set
`wallet = wire` and point `wallet_url` at a wallet on this machine: one
serving the BRC-100 wallet wire (`http://`, which `bfinger serve-wallet` and
[tools/walletd](../tools/walletd/README.md) serve), or a desktop wallet's
JSON interface (`json+http://127.0.0.1:3321`, BSV Desktop).

**Somebody pays you**: `bfinger pay <your identity key> 50000` on their side,
`bfinger receive notice.json` on yours (section 10).

**You mine it** (coinbase: only on a regtest chain you run, for development
and tests; no public network answers it): `bfinger fund -blocks 101` calls
`generatetoaddress` on your node (coinbase matures after 100 blocks), and
`fund -rescan -blocks N` recovers coinbase a run mined but did not record.

**Whose coin pays.** With `funding = home` (the default) fees come from
`wallet.json`, coin that is bfinger's own and that nothing else spends;
`wallet = wire` alone changes who signs, not where the coin is. With
`wallet = wire` and `funding = wallet`, the wire wallet funds, signs and
broadcasts every mined transaction (funding tree, tokens, payments, the kill
sweep) from its own coin, so `fund` is not needed; bfinger still builds the
carrier and signs the inputs only it can. That needs a wallet implementing the
action flow, such as `tools/walletd` (`serve-wallet` does not), and that
wallet's coin is shared with whatever else uses it. A carrier's spend of its
funding output never reaches the chain, so bfinger tells the wallet which
outputs it used, and refuses a transition (exit 1) when an output it would
spend is gone from the wallet's basket, or the basket is empty: a second
carrier on one output retracts every record that tree funded. Trees funded
under `funding = home` are not checked, `kill` never consults the basket, and
`doctor` compares the two views on its `funding` and `basket` lines.

### Create and update

```console
$ bfinger create alice@example.com -set status=available -set plan="shipping 2.0" -yes
$ bfinger status "back soon" -yes
$ bfinger status -set plan="shipping 2.1" -unset status -yes
```

`create` publishes sequence 1 and refuses (exit 1) if a state exists. `status`
publishes an update; a bare positional is `-set status=<text>`, and an address
there is refused rather than published as your status. `-expires 720h` bounds
the window for that record only; the lower bound is always the build time.
Every transition ends with a result block on standard output:
`alice@example.com seq 12 update`, then its `token` and `carrier`.

Owner commands act on the identity in the home (`~/.bfinger` unless `-home`,
`BFINGER_HOME` or `home =` says otherwise). Only `create` (your address),
`pay` (the payee) and `domain-docs` (the handle) take an address. A second
identity is a second home, for example a config naming
`home = /home/alice/.bfinger-work` passed with `-config`.

### Not waiting for a block

By default a transition returns once its token is mined. To return in seconds:

```
proofs = async
```

The broadcaster (an `arcade:` or `arc:` leg, the default) checks policy and
reports acceptance; a refusal stops the transition before anything is
published. `arcade_key` is sent to it as a bearer token. The result block then reads `token <txid> (accepted, proof pending)`,
and readers see `VERIFIED-UNMINED` (a lookup exits 0, `verify` 1). The proof
is collected by your next transition sent with `-yes`, or by
`bfinger publish -resume`; other commands do not collect it. Collecting
re-publishes the proven token, each host checks it against its own headers,
and readers then see `VERIFIED`. `doctor` lists anything waiting.

Updates can follow each other faster than blocks, each spending the unmined
one before it. Change from other unproven transactions is held until it mines;
if nothing is left to spend, the command says so and sends nothing.
`proofs = async` with `settle = tcp:` is refused unless `funding = wallet`,
because bare ingress acknowledges nothing.

### Writing a plan

In `bfinger status -set plan=@plan.txt -yes`, `-set k=@file` reads a value
from a file, trailing newlines trimmed. The command prints
`body N of 16384 bytes` and refuses over the bound. A value may hold printable
text, newlines, tabs, emoji and ANSI SGR color; any other escape sequence,
control or zero-width or bidirectional character, more than 200 lines or a
line over 512 columns is refused by line number. Readers show color only with
`-ansi`, so write for plain text first; half-block art on a colored
background keeps its shape as a silhouette without color.

**Stores.** `bfinger status -store plan=@plan.txt -unset plan -yes` publishes
the value in a carrier of its own that the record commits to, so the record
stays small (one trailing newline is trimmed). A reader fetches each store
after the record verifies and prints it where a body field of that name would
be; `-field` finds it too. Stores carry forward until `-unstore name`;
`-store` again replaces one. Content past the 64 KiB sub-record bound is
split, on character boundaries, into parts plus a manifest. Each carrier
spends one funding output, so a two-part store needs four with the record's
own; a larger funding tree is minted when needed (`-funding-count N`, default
16). Store content is not held to the 200-line display bound, so get a
document back through `-json`:
`bfinger alice@example.com -json | jq -r '.stores[] | select(.name=="doc") | .body.doc'`.

**Private stores.** `-private name=text` or `-private name=@file` publishes a
store meant only for readers you choose. Its entry commits to it by a root
salted with a secret and names no head, so neither a host nor a reader of your
record can find or match its carriers; the name is held to
`A-Z a-z 0-9 . _ -`. The command writes the store key, which is what opens the
store, to `~/.bfinger/private/<name>.json` (0600). Hand it to a reader; they
read the store with `bfinger alice@example.com -open note.json`, which proves
the store is the one your record commits to before printing it. Without the
key, the store reads `NO-TOKEN ... open it with -open`.

**Links.** A link shows a unit of another application under your name: a
site, an office, another identity.

```sh
bfinger link add site bweb:example.com -yes
bfinger link add knows bfinger:<identity key> -yes
bfinger link list
bfinger link remove site bweb:example.com -yes
```

A link is a relation (a word of yours, of `a-z`, `0-9` and `-`), the
application, and the unit as that application names it; for `bfinger` the
unit is an identity key. A relation that begins with a hyphen goes after
`--` (`bfinger link add -yes -- -x bweb:example.com`). `add` and `remove` publish an update, as `status`
does, take its flags, and send nothing without `-yes`; `list` reads this
home and sends nothing. The links are one public store named `links`,
replaced whole on each change (one funding output a change, plus the
record's own) and dropped with the last link. Everyone who reads your record
reads your links, so link only what you mean to show together.

A reader counts a link only when it is two-sided: the unit's own record names
your identity key back. `bfinger <address> -l` prints one `link` line each,
ending `two-sided`, `one-sided` or `unchecked`, and `-json` carries the same
in `links[]`. Links to another bfinger identity are checked, at the host your
record was read from, up to 16 a lookup, for 30 seconds in all and within
2,908,128 bytes read from the hosts in all (727,032 a check); the rest, and
any check that was cut off or that a host did not answer whole, read
`unchecked` with the reason. `one-sided` is said only when the other
identity's verified record, as the host served it, shows it does not name
you back; a host that serves an older record can still bring that about, so
set `-quorum` above 1 where it matters. A link into another application
reads `unchecked` here, because this tool does not read that application's
records. After a rotation, publish your links again from the other side: a
link names a key. A `links` store written with `-store links=...` must follow
the same grammar ([committed-record.md](committed-record.md) section 5), or
readers refuse it whole.

The store's content is sealed under a key only the store key holds, so the
hosts carry ciphertext. By default its carriers are signed under a key of the
store's own (kept in `~/.bfinger/carrier-keys/`, swept by `kill` like your
own trees), so a host cannot say whose they are; `-carrier-key identity` signs
them as you. `-originator inside` (the default) puts your identity and
signature inside the sealed content, which the reader checks against the
record; `-originator absent` leaves them out. Anyone holding the store key can
read the store: hand it over as carefully as the content deserves.

**Granting a reader.** Rather than handing over the store key itself,
`bfinger grant note bob@example.org -yes` (an address or an identity key)
writes a delivery for that one reader: the store key encrypted to them and
signed by you, wrapped with a nonce and the time, and anchored by a small
transaction you pay for, the chain's record that this reader was given this
content (`-reader-data TEXT` commits to anything you want to be able to prove
about the delivery later, without putting it on chain; the salt that opens it
stays in `~/.bfinger/anchors/`). They run `bfinger open note.bfd`, which
checks both signatures, decrypts the key with their own identity, reads your
record and proves the store against it. Nobody else can open that file. A host
can do the delivering instead: `grant note bob@example.org -release-only`
writes the release (that spends nothing), and the host runs
`bfinger deliver release.bfr -yes`, paying for the anchor itself; the host
learns who was granted what, never the key. The reader's `open` refuses a
delivery whose anchor is missing or is not this delivery's.

To hand a delivery over through a BRC-33 message box instead of by hand, add
`-messagebox https://messagebox.example.com` to `grant` or `deliver` (or set
the `messagebox` key): it is sent to the reader's box, authenticated as you.
The reader runs `bfinger inbox -messagebox https://messagebox.example.com`,
which writes each delivery for them under `~/.bfinger/deliveries/` and
acknowledges it, then `bfinger open` on the file. A box that wants payment is
refused, never paid.

**Granting a borg group.** `bfinger grant plan borg:HALL:ORIGIN:Team
-borg-hosts https://borg1.example.com,https://borg2.example.com` (the group by
its name or its 32-digit id, the organization as borg prints it) reads the
group's current key from its organization on the chain, through your own
header source and chain view, and writes a **group release**: the store key
sealed to that key and signed by you. Every member of the group's current
epoch opens it with `bfinger open plan.bfg -borg-hosts ...`, which reads the
member's own key of that epoch through borg; nobody else does. The file names
no member and spends nothing, so hand it to the members by any means. A
member removed later still opens releases made before the removal; grant
again after it, and the new release is sealed to the next epoch. A key that
cannot be confirmed on the chain stops the grant, and `-group-max-age BLOCKS`
refuses a key older than that. The organization's own limit applies anyway,
but an organization that never rotates on a schedule sets none: then, without
`-group-max-age`, nothing bounds the key's age. Set `borg_hosts` to skip the
flag. `-borg-hosts` takes one host or several (borg asks as many independent
hosts as the organization requires). A host can withhold, which stops the
grant with nothing sealed, but cannot roll a group back to an older epoch:
the chain shows the state it stops at spent, and this home keeps the highest
epoch it has seen of each group in `borg-groups.json` (a corrupt file stops
every group grant and open until it is restored or removed). A reader older
than group releases refuses the file as a release that does not verify.

Or send it in an envelope to the reader's bbox office: add `-office OFFICE` to
`grant` or `deliver`. The delivery travels as the envelope's text (a line
`bfinger delivery v1`, then base64 in lines of 64, since bbox prints at most
512 columns of a line); the reader saves that text from `bbox read` to a
file and runs `bfinger open` on it, as on a delivery file. The envelope's
carrier is funded from this home's coin, like a payment through an office
(section 10).

`UNSUPPORTED` on a store means the reader lacks a store feature; a reader too
old for stores refuses the record with
`REFUSED-DECODE ... field has the wrong shape: ref`. Both are cured by
upgrading the reader.

### When something did not land

`doctor` lists the journal, one line per transition, including `EF FAILED` and
`PUBLISH FAILED`. `bfinger publish -resume [-facade URL]` re-sends the current
state's objects. It collects waiting proofs, then rebuilds the store carriers
(parts before their manifest), the carrier and the token from the state file
and posts them. It never re-mints and never broadcasts through the settlement
leg, since a superseded sequence re-broadcast would fork the directory. A host
answers `DUPLICATE` for what it holds, so it is safe to repeat, and `-facade`
seeds a second facade. The state file records a transition as soon as its
token is settled, so when the object leg fails (`PUBLISH FAILED`),
`-resume` is the fix. A `create` whose funding tree was settled but whose
record was not continues from that tree when run again.

### Rotating your key

A rotation is **two transitions** plus a domain edit. `bfinger rotate -yes`
publishes a `rotate` record, signed by the current key, naming a new
successor, and prints the resolve answer to publish for it. The next
transition signs under the successor and promotes it. Then update the resolve
document: until it names the new key, readers refuse with `REFUSED-KEY`, and
pinned readers can follow the rotation only while it is the record before the
current one (section 6). A second `rotate` while one is pending is refused,
and a leftover successor file from an aborted rotation must be removed by
hand; the error says so.

`rotate -successor <key>` hands over to a key this home can already sign with,
such as a wire wallet's: with `wallet = wire` in a home still publishing under
its key file, the wallet's identity is the default. The old key file is kept
as `identity-prev-<seq>.json`, because coin is locked to its fund key.

### Retiring and killing

`bfinger retire -confirm RETIRE -yes` publishes kind 4 with an empty body;
`status` and `rotate` then refuse. Hosts keep serving it, which is how readers
learn the address was retired rather than absent.

`bfinger kill -confirm KILL -yes` is **irreversible**. It settles one sweep
per funding tree, spending every output, waits for each to be mined and
publishes it. Every carrier those trees funded becomes a double spend, hosts
drop the records, and readers get `NO-TOKEN` (or `REFUSED-KILLED`, from a
reader that asks its own node with `-kill-check`, section 5). Without `-yes` (under
`funding = home`) it prints each sweep and sends nothing. Mechanics and
recovery: [docs/owner-flow.md](owner-flow.md).

`kill` sweeps the trees `state.json` lists. A home that lost its state, or was
restored from a copy older than its latest tree, adds `-recover`:
`bfinger kill -confirm KILL -recover [alice@example.com] -yes` asks the lookup
host (`host`, else the one the address's domain names) for the identity's
carriers, walks each record back to the create and through its stores, takes
every funding tree those carriers spent, and sweeps them all. It needs only
the key, and coin for the fees. A tree no carrier ever spent cannot be found
this way, and trees locked to a key the home no longer holds are named and
left.

## 9. Being findable

For `alice@example.com` to resolve, `example.com` serves a manifest and a
resolve answer.
`bfinger domain-docs alice@example.com -host https://finger.example.com [-key HEX] [-out DIR]`
contacts nothing and writes `manifest.json` and
`.well-known/metanet-handles/by-handle/alice.json` into `DIR` (default
`bfinger-site`); run it once per handle into the same directory. `-key`
defaults to this home's identity (the wallet's under `wallet = wire`). Serving
them: [docs/self-host.md](self-host.md). You do not need the domain to
publish; without it, readers use your key and `-host`. What a reader checks:

- **The manifest** is `https://example.com/manifest.json`, https only, no
  fallback. `metanet.overlays.ls_finger` is the host base URL (the reader
  appends `/lookup`); without it and without `-host` a lookup stops with
  `example.com does not name ls_finger in its manifest and no -host is configured`.
  `metanet.handles` must be present with a `version` of major 1; its `resolve`
  URL is optional (absent, the well-known path is used) and must be https.
- **The resolve answer** to `GET <resolve URL>?handle=alice` (bare handle, no
  `+tag`) is
  `{"metanetHandles":"1.0","handle":"alice","domain":"example.com","identityKey":"02abab…abab","ttl":3600,"revoked":false}`.
- **The echo check**: `handle` and `domain` must equal what was asked, which
  catches a static file answering every handle:
  `endpoint echoed "bob" at "example.com", not the handle asked for`.
- `identityKey` is 66 hex characters beginning `02` or `03`; `metanetHandles`
  must have major version 1; `revoked: true` or HTTP 410 is a revocation and
  HTTP 404 means not registered; `ttl` is not acted on.
- **The handle certificate**, where the manifest declares a certifier
  (`metanet.trust`): a `certificate` in the answer must pass BRC-169 section
  4.1 (the certifier's signature, the certifier is the domain's key, the
  handle and domain, the subject is the `identityKey`), and its revocation
  outpoint is asked of your own node (`asset`, or the `asset:` entries of
  `chain`). A certificate that fails, or one your node shows revoked, refuses
  the name as `REFUSED-KEY` before any host is asked. No certificate (or
  `{}`) is read as before, the domain's word, and `-json` says
  `"certificate": "absent"`; `"none"` is a domain with no certifier,
  `"signed"` a certificate whose revocation no node of yours answered, and
  `"verified"` all five checks. A lookup prints a one-line warning on
  standard error for `absent` and `signed`.
- **Sending value or a store key.** `pay` and `grant` to a handle on a
  domain that declares a certifier need its certificate checked whole:
  `absent` (no certificate, which is what a stripped one looks like) and
  `signed` are refused, naming the identity key, which you can give
  directly once you have checked it out of band. `-allow-uncertified` takes
  the domain's word for one run. A domain that issues no certificates yet,
  such as one that only declares its certifier, is refused this way by
  default.

## 10. Payments

An identity key is a payment root, so any directory entry is payable:
`bfinger pay alice@example.com 1000 -yes` (an address or identity key, then a
positive amount in satoshis) derives a BRC-29 destination from the recipient's
key with a fresh prefix and suffix, pays it, waits for it to be mined (asking
the broadcaster, then the chain view), and writes a **notice** to
`~/.bfinger/payments/<txid>.json`: sender key, derivation, txid, output, and
the BEEF with its proof. It resolves the recipient before reading your node
settings, so a bad address fails as a resolution error. Deliver the notice by
any means.

The notice is written as soon as the payment is sent, and rewritten with the
proof once it mines. The wait is bounded (an hour through an `arcade:` or
`arc:` leg, since public blocks can be slow; ten minutes through `rpc:` or
`tcp:`); if it runs out, `pay`
still succeeds and reports `sent, proof pending`, the notice stays valid
(`receive` fetches the proof by txid once the payment has a block), and the
change is held until a later command collects its proof.

`kill` records each sweep in the state as soon as it is sent and posts it to
the hosts before waiting for its block, so a slow block never leaves records
standing. If posting fails, run `kill` again: it re-posts the recorded sweep
rather than building a second one.

`bfinger receive notice.json` adds it to the recipient's coin, and refuses
unless the notice is addressed to this identity, its BEEF matches its txid and
output, its proof is in *your* header source, and the output is locked to the
key derived from the sender. A repeat prints `already held`; keep notice
files, they recover a payment a crash dropped. With `funding = wallet`, `pay`
is funded by the wallet and `receive` hands the payment to the wallet
(`internalized by the wallet`).

**Paying through an office.** A record can name its owner's bbox office:
`bfinger status -set office=OFFICE -yes`, where OFFICE is the identifier
`bbox office` printed (`NAME_SUFFIX`); anything else is refused. `pay` reads
the recipient's record first (for an identity key, only with `host` set), and
when it names an office, the payment goes inside an encrypted envelope to that
office instead of on chain, as the bbox specification's section 10 has it:

- `pay` does **not** broadcast the payment. The recipient reads the envelope
  with bbox, which checks the payment against their own headers and
  internalizes it, which broadcasts it. `pay` prints the envelope, the
  payment's txid and the times below, and keeps its own record in
  `~/.bfinger/payments/<txid>.json` (`receive` refuses that record: it is the
  sender's, not a notice).
- The envelope is open 24 hours (`-expires`, at least 2h). The recipient
  internalizes until an hour before it closes.
- The record is written the moment the payment exists, before the envelope
  is sealed, so a run that stops part way still leaves what `reclaim` needs.
- An hour after it closes, `bfinger reclaim -yes` puts the payment's coin back
  in your pool, if every chain source you configured (the chain view and each
  node, mempool included) shows it unspent; one that names a spender keeps it
  out. A payment whose coin something else spent can never be: `reclaim`
  returns what is left of it and drops its change. It also records a payment
  the recipient internalized, and without `-yes` only lists and changes
  nothing. Keep your chain sources your own: they decide whether the coin is
  still yours.
- `-m TEXT` sends a message with the payment. `-office OFFICE` pays through an
  office the record does not name; `-broadcast` pays on chain as above even
  when it names one. A record that cannot be read stops `pay`, and says so,
  rather than paying around the owner's choice (the message gives the
  `-broadcast` command for the identity key, to pay on chain deliberately);
  one that does not exist pays on chain. An identity key with no `host` set
  is paid on chain, with a note, since its record is not read.
- A record is read as the hosts serve it: one that still names an office its
  owner left delays the payment (it waits unread in that office, and comes
  back by `reclaim`), it does not lose it.

The envelope's carrier comes from a small funding tree minted from your pool,
with bbox's own publisher (its state in `~/.bfinger/bbox/`); it is published
through your `facade`, and needs the embedded wallet and `funding = home`.

## 11. Troubleshooting

| What you see | Meaning, exit | Fix |
| --- | --- | --- |
| `header source woc:test is the test network but network is main; ...` | 2. | Match `network` to the source. |
| `header fails its proof of work` | The source lied, or serves another chain, 2. | Check `network`; use another source. |
| `flag provided but not defined: -x` | A global flag after the address, or a reader flag before a command word other than `verify`, 2. | Global flags go first. |
| `known_keys line N: ...` / `...group or world writable` | Bad pin store, 2 for every command. | Fix the named line, or `chmod 600`. |
| `REFUSED-KEY ... names a different identity than the domain resolved` | Usually a rotation without the domain edit, 1. | Update the resolve answer. |
| `REFUSED-KEY ... no rotation signed by the pinned key names it` | Key changed without a rotation you can follow, 1. | Check out of band; `keys trust -force`. |
| `manifest for example.com: ... status 404` | No `/manifest.json`, 2. | Publish one; the path is fixed. |
| `rpc and asset must be configured for coinbase funding` | `fund` with neither `-txid` nor `-beef`, which mines on a regtest node, 2. | Use `fund -txid` or `fund -beef`. |
| `settle must be configured on network regtest` | A private chain has no public broadcaster, 2. | Set `settle`. |
| `... pays nothing to this home's fund address ...` | `fund -txid` or `fund -beef` on the wrong transaction, 2. | Check the txid and fund address. |
| `... not mined yet; import it once it has a block, or hand over the wallet's BEEF with fund -beef` | `fund -txid` before the block, or `fund -beef -unmined refuse`, 2. | Wait for the block, or use `fund -beef`. |
| `the topic manager admitted nothing` | The facade took the POST, the host admitted nothing, 2. | Check the host's logs. |
| `another bfinger command is using the home ...` | Another command on this host holds the home, 2. | Wait for it, or stop `serve-wallet`. |
| `homelock: the home ... is leased to the host ...` | The home is used from another host, 2. | If nothing there uses it any more, run one command with `-take-lease` ([owner-flow.md](owner-flow.md#one-host-at-a-time)). In a container, set `BFINGER_HOST_ID`. |

## 12. Where to go next

More: [docs/owner-flow.md](owner-flow.md), [docs/privacy.md](privacy.md),
[docs/flows.md](flows.md), [docs/internals.md](internals.md),
[host/README.md](../host/README.md), and `testdata/golden/finger-v1.json` (one
worked vector, parsed by the Go and TypeScript code alike). `bfinger help`, or
`-h`, `-help`, `--help` on any command: exits 0 and does no work
(`bfinger init -h` creates nothing). `bfinger help` and `bfinger -h` answer
before the config file is read; a command's own `-h` after it, so a malformed
config makes that exit 2.

### Seams

Designed and hooked, not built: delegation and the `grants` and `media`
stores; a link certified by an organization, and link checks into other
applications; hooks;
host-side charging on the lookup route.

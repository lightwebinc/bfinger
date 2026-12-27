# Configuration

Every setting, flag and environment variable bfinger reads. A setting is taken
from the first of:

1. a command-line flag, when one exists and was given a non-zero value;
2. the environment, as `BFINGER_<KEY>` with the key in upper case;
3. the config file;
4. the built-in default.

An empty environment variable counts as unset, and a flag left at its zero
value never hides a configured one. Thirteen of the thirty-five keys have a global
flag; the rest are set only in the file or the environment, which keeps
credentials such as `rpc_pass`, `arcade_key` and `woc_key` off command lines.

`header_url` defaults to the public WhatsOnChain service on the network
(`woc:main` on mainnet, `woc:test` on testnet); regtest has no default. An
explicit `header_url` always wins, and every header is checked for its proof
of work whatever the source. `host` and `facade` have **no default**: each is
the address of somebody's deployment. A reader on mainnet needs no setting at
all.

**No node is needed** on mainnet or testnet. The chain view (`chain`) defaults
to WhatsOnChain and the settlement leg (`settle`) to GorillaPool's public
arcade, so a publisher sets `facade`, pays its fund address
from any wallet, and imports the payment with `fund`. A node of your own is
the stronger option for both, and every backend is a setting.

## The config file

The first of these that is set names the file, whether or not it exists:

| Order | Path |
| --- | --- |
| 1 | `-config PATH` |
| 2 | `$BFINGER_HOME/config` |
| 3 | `$XDG_CONFIG_HOME/bfinger/config` |
| 4 | `~/.bfinger/config` |

A missing file means the defaults. The grammar is one `key = value` per line;
a line starting `#` is a comment and blank lines are ignored. There are no
sections, quoting, continuations or inline comments, so
`host = https://a.example # note` stores the note too.

```
# ~/.bfinger/config
header_url = woc:main
timeout    = 15s
quorum     = 2
```

An unknown key stops every command, `doctor` included, at exit 2, because an
ignored misspelling would leave a setting at its default with no sign:

```console
$ bfinger doctor
bfinger: /home/alice/.bfinger/config: config: unknown key: line 1: "hots"
```

- **`-home` does not move the config file**, which is read before flags are
  applied: `bfinger -home /tmp/scratch doctor` still reads `~/.bfinger/config`.
  For an isolated run pass `-config` and `-home`, or set `BFINGER_HOME`, which
  moves both.
- **`-home` overrides a `known_keys` line in the file**, because the flag
  recomputes the pin store path; `BFINGER_HOME` does not. Pass `-known-keys`
  beside `-home` to keep the file's store.
- **`quorum = 0`** in the file or environment exits 2, while `-quorum 0` is
  ignored, because zero is the flag's "not set" value.

`bfinger doctor` prints what a combination of file, environment and flags
resolved to: the home, pin store, header source, node, chain view, facade,
settlement leg and fee policy.

## Keys

| Key | Flag | Default | Meaning |
| --- | --- | --- | --- |
| `home` | `-home` | `~/.bfinger` | the state directory: pin store, identity, wallet, state, journal |
| `host_id` | `-host-id` | none | this host's identity for the home's lease ([owner-flow.md](owner-flow.md#one-host-at-a-time)), in place of the machine identifier and host name: for a host with no lasting identity of its own, above all a container. Keep it the same across restarts and different between instances. Hashed before it is written. Set it in the environment (`BFINGER_HOST_ID`) or a config file outside the home, never in the home's own `config`: that file moves with the home, so two hosts would read as one and the lease would refuse neither; a `host_id` there is refused (exit 2) unless `BFINGER_HOST_ID` or `-host-id` replaces it |
| `host` | `-host` | none | the overlay host to look up at. Unset, the domain's manifest names it (`ls_finger`). Required to look up by identity key |
| `header_url` | `-header-url` | `woc:<network>` on `main` and `test`; none on `regtest` | the header source every proof is checked against (see [Header sources](#header-sources)). Needed by lookups, `verify`, `keys verify`, `receive`, `fund -txid`, and a publisher without a node |
| `network` | none | `main` | `main`, `test` or `regtest` (any private chain). Sets the proof-of-work floor and the fund address prefix. A `woc:` source must name the same network |
| `known_keys` | `-known-keys` | `<home>/known_keys` | the pin store ([format](known-keys.md)) |
| `quorum` | `-quorum` | `1` | lookups: how many hosts must answer identically ([host selection](host-selection.md)) |
| `private_hosts` | `-private-hosts` | `false` | name resolution: `true` lets a name's domain be at an address that is not public (loopback, a private network, link-local), for a lab or a domain served inside a private network. It is off by default because a name comes from someone else, and with it on a name can point the reader at any host this machine can reach. An address in place of a domain (`alice@10.0.0.1`) is not a name and is refused either way; use `-host` with an identity key |
| `timeout` | `-timeout` | `15s` | every request, as a Go duration |
| `facade` | none | none | every sending command and `publish -resume`: the overlay host base URL the objects are posted to (`<facade>/submit`), or several separated by commas, each sent every object (an object counts once one took it; each that missed it is named on stderr). `publish -facade` overrides it for one run |
| `borg_hosts` | none | none | `grant` to a borg group and `open` of a group release: the borg hosts the group's organization is read from, comma separated, two or more for a read a single host cannot steer. `-borg-hosts` overrides it |
| `messagebox` | none | none | `grant`, `deliver` and `inbox`: the BRC-33 message box server private store deliveries are sent through and taken from |
| `settle` | none | `arcade:main` on `main`, `arcade:test` on `test`; none on `regtest` | every sending command, see [Settlement legs](#settlement-legs) |
| `arcade_key` | none | none | bearer token for an `arcade:` or `arc:` leg, sent nowhere else |
| `proofs` | none | `wait` | `wait`: a transition returns once its token is mined and proven (a wait that runs out after the token was sent continues as `async`). `async`: once the network has accepted it; a later command collects the proof. `async` refuses `settle = tcp:` unless `funding = wallet` |
| `chain` | `-chain` | `woc:<network>` on `main` and `test`; `asset:<asset>` when `asset` is set | where transactions, proofs and spends are read, see [Chain views](#chain-views). Every proof it answers is checked against `header_url` |
| `woc_key` | none | none | a WhatsOnChain API key, for more than its free 3 requests a second |
| `fund_unmined` | none | `accept` | `fund -beef`: `accept` takes a payment not mined yet whose parents are proven, held until its proof arrives; `refuse` takes only a mined one. `fund -unmined` overrides it for one run |
| `fee_rate` | `-fee-rate` | `100/1000` | the miner fee, satoshis per bytes (`SATS/BYTES`, or a whole number of satoshis a byte), see [Miner fees](#miner-fees) |
| `fee_source` | `-fee-source` | `static` | `static`: `fee_rate`. `arc`: the policy the broadcaster publishes, live |
| `fee_floor` | `-fee-floor` | `100` | the least fee one transaction pays, satoshis |
| `fee_dust` | none | `100` | the least change kept as an output; less goes to the fee |
| `fee_min_rate` | none | `100/1000` | `fee_source = arc`: the least rate a live policy may lower to |
| `fee_max_rate` | `-fee-max-rate` | `100/1000`, the network rate | a cap on the rate: a static `fee_rate` above it is lowered to it, and a broadcaster's policy above it refuses the transaction until you raise it |
| `fee_max_tx` | none | `0`, none | the most one transaction may pay; a fee above it is refused, not paid |
| `fee_policy_urls` | none | the `arcade:` or `arc:` leg | `fee_source = arc`: comma-separated broadcaster URLs asked for their policy; the highest rate wins |
| `rpc` | none | none | a node's JSON-RPC URL: coinbase funding only (a regtest chain you run) |
| `asset` | none | none | a node's asset HTTP API. Kept for configurations written before `chain`: set alone, it is the chain view (`asset:<url>`) |
| `rpc_user` | none | `bitcoin` | the node's basic-auth user |
| `rpc_pass` | none | `bitcoin` | the node's basic-auth password |
| `topic` | none | `tm_finger` | the topic objects are published to, and the one `domain-docs` names in the manifest |
| `originator` | none | `bfinger` | the BRC-100 originator string presented to a wallet |
| `wallet` | none | `embedded` | `embedded`: bfinger's own key and coin in the home. `wire`: a BRC-100 wallet on this machine at `wallet_url` signs; coin stays in the home |
| `wallet_url` | none | `http://127.0.0.1:3301` | the wallet's base URL, loopback only (neither carries authentication): `http://` for the wallet wire, `json+http://` for a desktop wallet's JSON interface (BSV Desktop, `json+http://127.0.0.1:3321`) |
| `funding` | none | `home` | `home`: fees come from the home's coin and bfinger settles. `wallet`: the wire wallet funds, signs and broadcasts every mined transaction; needs `wallet = wire`, a node, and `-yes` (never `-dry-run`) on every sending command |

`network`, `wallet`, `funding`, `proofs`, `fund_unmined`, `private_hosts` and `fee_source`
accept only the values listed, and `timeout`, `quorum` and the fee keys must
parse; anything else exits 2 naming the key.

**When a node is needed.** On mainnet and testnet, never: the chain tip comes
from `header_url`, transactions and proofs from the chain view (WhatsOnChain by
default), and the broadcast from the public arcade. `rpc` and `asset` are
needed only by `fund` without `-txid` or `-beef` (mining or `-rescan`,
coinbase: only on a regtest chain you run, for development and tests). On a
regtest chain, name the leg in `settle` and, unless every command runs with
`proofs = async` through an `arcade:` leg, a node in `chain` (or `asset`).

## Chain views

`chain` names where bfinger reads a transaction, its proof and whether an
output is spent. It is a comma-separated list; each item serves every
question, or the one its prefix names (`tx=`, `proof=`, `spend=`, `known=`).

| `chain` | Reads from |
| --- | --- |
| `woc:main`, `woc:test` | the public WhatsOnChain API, the default on `main` and `test`. Free up to 3 requests a second; `woc_key` raises it |
| `asset:http://node.example.com:8090` | a node's asset API, for everything |
| `asset:http://node.example.com:8090,woc:main` | a node, with WhatsOnChain for what the node lacks |
| `woc:main,spend=asset:http://node.example.com:8090` | WhatsOnChain, with a node's spend view |

A transaction must hash to the txid asked for, and every proof must verify
against `header_url`, so a lying source causes a refusal, never a false
import. "Not mined yet" and "unspent" cannot be checked and are the source's
word; a node of your own makes them yours.

## Settlement legs

`settle` names where mined transactions are broadcast.

| `settle` | Leg |
| --- | --- |
| `arcade:main`, `arcade:test` | GorillaPool's public arcade, no key: the default on `main` and `test` |
| `arcade:https://arcade.example.com` | any arcade installation, your own included; bfinger posts to `<url>/tx` |
| `arc:https://arc.example.com` | an ARC installation; `/v1` is added to a URL with no path. One that wants a key takes `arcade_key` |
| `rpc:http://node.example.com:8332` | a node that acknowledges, with `rpc_user` and `rpc_pass` |
| `tcp:ingress.example.com:8725` | bare EF to an ingress, no acknowledgement |

An `arcade:` or `arc:` leg also answers for the proofs of what it broadcast,
and its acceptance is held to the chain view's spends: an input the chain
view shows spent by another transaction is a refusal, whatever the leg said.
A value written before these defaults, such as
`arcade:https://arc.gorillapool.io/v1`, keeps working as it was.

## Miner fees

A transaction pays `ceil(size * SATS / BYTES)` satoshis, at least
`fee_floor`. The default is the network's rate, `100/1000` (100 satoshis a
kilobyte), with a 100 satoshi floor, so a small record update pays the floor.
The kill switch's sweep pays by the same policy.

`fee_source = arc` asks the broadcaster for the fee policy it publishes
(ARC's policy endpoint, which arcade answers too) every five minutes, held between `fee_min_rate` and
`fee_max_rate` (default `100/1000`, the network rate, so bfinger never
overpays; a broadcaster asking more is refused until you raise it), so an endpoint
that fails or lies cannot raise the fee. With no
`fee_policy_urls` it asks the `arcade:` or `arc:` leg itself. A policy that
cannot be fetched falls back to the last good answer for a day, then to
`fee_rate`. `doctor` shows which is in force.

## Header sources

Every proof is checked against the block headers of one source, so the source
is the root of trust for every VERIFIED.

| `header_url` | Source | What is checked |
| --- | --- | --- |
| `woc:main`, `woc:test` | the public WhatsOnChain API | each header is hashed here and must carry the work its bits claim; on `main` it must also claim at least difficulty 4e9 |
| `chaintracks:https://host/v2` | a chaintracks v2 service, public or your own | the same, at the configured `network` |
| `arcade:https://host` | the chaintracks server an arcade installation carries (`/chaintracks/v2` is added) | the same |
| `chaintracks:http://127.0.0.1:8090/chaintracks/v2` | bheaderd, the header daemon a host runs for itself ([bheader](https://github.com/lightwebinc/bheader)), at its chaintracks v2 routes. It also answers arcade's routes, so `arcade:http://127.0.0.1:8090` reads the same daemon | the same |
| `bhs:https://host:8080` | a block-headers-service (`/api/v1` is added to a URL with no path), one that needs no token | the same |
| `wallet:http://127.0.0.1:3321` | a BRC-100 wallet's HTTP interface: the headers your wallet already follows | the same: the wallet answers each header's 80 bytes, and they are hashed here |
| `https://host:port` | the native header read API (`GET /v1/tip`, `GET /v1/root/{height}`) of an overlay bridge or of bheaderd | nothing further: it serves roots, not headers, so run it yourself |

A source that serves headers cannot lie about a root without mining a header at
the floor, about 1.7e19 hashes on mainnet. For the strongest check, run your
own header daemon (bheaderd, following several sources run by different
parties), chaintracks service or node. On a server that runs one, point
`header_url` at it: `chaintracks:http://127.0.0.1:8090/chaintracks/v2`. A header that fails the check is an error
(exit 2), never a refusal: a lying source is not a failed proof.

## Environment variables

| Variable | Effect |
| --- | --- |
| `BFINGER_<KEY>` | one per key, for example `BFINGER_HEADER_URL`, `BFINGER_RPC_PASS`. Overrides the file; a flag overrides it |
| `BFINGER_HOME` | the state directory **and** where the config file is looked for |
| `XDG_CONFIG_HOME` | the third place the config file is looked for |
| `HOME` | the default home is `$HOME/.bfinger` |
| `LC_ALL`, `LC_CTYPE`, `LANG` | the first one set decides whether the terminal is UTF-8; if it names no UTF-8 encoding, `-ascii` is the default. None set is UTF-8 |

`NO_COLOR` and `TERM` are not consulted: bfinger adds no color of its own, and
a record's color is shown only with `-ansi`, honored as typed.

## Global flags

These go before the address or command word; parsing stops at the first word
that is not a flag. A reader flag given before the address is moved after it,
so `bfinger -ansi alice@example.com` and `bfinger alice@example.com -ansi` are
the same command.

| Flag | Default | Notes |
| --- | --- | --- |
| `-config PATH` | see [The config file](#the-config-file) | |
| `-home DIR` | `~/.bfinger` | key `home` |
| `-host-id ID` | none | key `host_id` |
| `-take-lease` | `false` | no key: move the home's lease to this host, once ([owner-flow.md](owner-flow.md#one-host-at-a-time)) |
| `-host URL` | the domain's manifest | key `host` |
| `-header-url SOURCE` | `woc:<network>` (none on regtest) | key `header_url` |
| `-known-keys PATH` | `<home>/known_keys` | key `known_keys` |
| `-chain SPEC` | `woc:<network>` | key `chain` |
| `-fee-rate S/B` | `100/1000` | key `fee_rate` |
| `-fee-source SRC` | `static` | key `fee_source` |
| `-fee-floor N` | `100` | key `fee_floor` |
| `-fee-max-rate S/B` | `100/1000` | key `fee_max_rate` |
| `-quorum N` | `1` | key `quorum` |
| `-private-hosts` | `false` | key `private_hosts` |
| `-timeout DUR` | `15s` | key `timeout` |
| `-v` | `false` | print every verification step on stderr |
| `-json` | `false` | machine output, stable schema |
| `-version` | `false` | print the version and exit, before the config file is read |
| `-h`, `-help`, `--help` | | print the usage and exit 0, before the config file is read |

## Reader flags

For a lookup (`bfinger <acct|identity-key>`) and `verify <acct>`, on either
side of the address. `-json` and `-v` are also global flags.

| Flag | Default | Notes |
| --- | --- | --- |
| `-l` | `false` | the full record: full key, fingerprint, txids, window, stores, refs, hosts |
| `-field NAME` | none | print one body field, or a store of that name, and nothing else. Prints nothing when the field is missing or on a refusal, so branch on the exit status |
| `-json` | `false` | one indented object. Wins over `-field` |
| `-v` | `false` | the step trace on stderr; `verify` always prints it |
| `-open FILE` | none, repeatable | a private store's store key, handed to you by its publisher: the store is read and proven against the record |
| `-yes` | `false` | accept a first-contact pin without prompting. Required in a script |
| `-accept-unmined` | `true` for a lookup, `false` for `verify` | exit 0 on `VERIFIED-UNMINED`. Turn off with `-accept-unmined=false` |
| `-kill-check` | `false` | ask a node of your own whether the carrier's funding output was swept by a mined transaction: the owner's kill, reported as `REFUSED-KILLED`. Asks only `asset` and the `asset:` entries of `chain`, never a public index such as `woc:`; with none configured it is a usage error. The spender is fetched and must spend that output, and its proof must verify against your headers. A spend not mined yet is a warning on stderr and does not refuse |
| `-ansi` | `false` | let a record's color through: SGR sequences only, re-validated, each colored value ending with a reset |
| `-ascii` | `false`, or `true` when the locale is not UTF-8 | print characters above 7 bits as `?` |
| `-watch` | `false` | poll and print every change until interrupted |
| `-interval DUR` | `15s` | the poll interval with `-watch` |
| `-once` | `false` | with `-watch`, exit after the first change, with that answer's exit status |

## `keys` flags

Flags go on either side of the address. `list` and `verify` take none; `-h` or
`help` after either prints the usage.

| Subcommand | Flag | Default | Notes |
| --- | --- | --- | --- |
| `trust <acct>` | `-key HEX` | none, required | a 33-byte compressed key, `02` or `03`, a point on the curve in its one encoding |
| `trust <acct>` | `-fingerprint SHA256:...` | none | refuse unless the key hashes to this |
| `trust <acct>` | `-force` | `false` | replace an existing or retired pin |
| `forget <acct>` | `-all` | `false` | remove the `@rotated-from` history too |

## Owner command flags

The sending commands (`create`, `status`, `rotate`, `retire`, `kill`, `pay`,
`grant`, `deliver`)
spend real funds and send nothing without `-yes`: they build, print and
discard, saying so on stderr. Under `funding = wallet` they refuse to run
without `-yes` or with `-dry-run` (exit 2).

| Command | Flag | Default | Notes |
| --- | --- | --- | --- |
| `fund` | `-txid TXID` | none | import the outputs of a mined payment you sent to the fund address from your own wallet, read from the chain view, after checking its proof against `header_url`; mines nothing. A way to fund a wallet on mainnet and testnet |
| `fund` | `-beef FILE` or `-beef -` | none | import a payment to the fund address that your wallet handed over as BEEF (binary or hex; `-` reads standard input). Nothing is looked up: the proof, or an unmined payment's proven parents, are checked against `header_url` |
| `fund` | `-unmined accept\|refuse` | the `fund_unmined` key | with `-beef`: whether a payment not mined yet is taken. Taken, its outputs are held until a later command collects its proof |
| `fund` | `-blocks N` | `101` | coinbase: only on a regtest chain you run (development and tests). Blocks to mine to the fund address; coinbase matures after 100 more |
| `fund` | `-batch N` | `30` | coinbase: only on a regtest chain you run (development and tests). Blocks per `generatetoaddress` call |
| `fund` | `-rescan` | `false` | coinbase: only on a regtest chain you run (development and tests). Re-read the last `-blocks` blocks for coinbase this wallet holds, instead of mining |
| `pay`, `grant` | `-allow-uncertified` | `false` | send to a handle whose domain declares a certifier without a fully checked certificate (none served, or revocation not checked): the domain's word, for this run |
| `pay` | `-office OFFICE` | the office the recipient's record names | pay inside an envelope to this bbox office; the payment is not broadcast by the payer |
| `pay` | `-broadcast` | `false` | pay on chain and write the notice, even when the recipient's record names an office; skips reading the record |
| `pay` | `-expires D` | `24h` | how long an envelope with a payment stays open, at least `2h` |
| `pay` | `-m TEXT` | none | a message sent with a payment through an office |
| `reclaim` | `-yes` | `false` | put back the coin of a payment through an office an hour after its envelope closed, when every chain source configured shows it unspent; without it, only list |
| `grant`, `deliver` | `-office OFFICE` | none | also send the delivery in an envelope to the reader's bbox office |
| `create`, `status`, `rotate` | `-set k=v`, `-set k=@file` | none, repeatable | set a body field, from a file with `@`; the key `office` must be a bbox office identifier |
| `create`, `status`, `rotate` | `-unset k` | none, repeatable | remove a body field |
| `create`, `status`, `rotate` | `-store name=text`, `-store name=@file` | none, repeatable | publish the value as a sub-record in its own carrier and commit to it from the record |
| `create`, `status`, `rotate` | `-private name=text`, `-private name=@file` | none, repeatable | publish the value as a private store: salted root, no head, sealed content; its store key goes to `private/<name>.json` |
| `create`, `status`, `rotate` | `-carrier-key child\|identity` | `child` | with `-private`: the store's carriers under a key of its own (funding = home only), or under the identity |
| `create`, `status`, `rotate` | `-originator inside\|absent` | `inside` | with `-private`: whether the sealed content names and is signed by the identity |
| `create`, `status`, `rotate` | `-unstore name` | none, repeatable | drop a sub-store from the record |
| `create`, `status`, `rotate` | `-expires DUR` | `0`, unbounded | the validity window's upper bound, from now |
| `create`, `status`, `rotate` | `-funding-count N` | `16` | outputs per funding tree when one is minted |
| `create`, `status`, `rotate` | `-funding-sats N` | `1` | satoshis per funding output |
| `create`, `status`, `rotate` | `-yes` | `false` | **enables the spend** |
| `create`, `status`, `rotate` | `-dry-run` | `false` | build and print, send nothing |
| `rotate` | `-successor HEX` | a fresh key file; with `wallet = wire`, the wallet's identity | the identity key to hand over to |
| `retire` | `-confirm RETIRE` | none, required | compared literally |
| `retire` | `-yes`, `-dry-run` | `false` | as above |
| `kill` | `-confirm KILL` | none, required | compared literally |
| `kill` | `-yes` | `false` | **enables the spend**; without it each sweep's hex is printed and nothing is sent |
| `kill` | `-recover [address]` | `false` | find the funding trees at the lookup host (`host`, else the one the address's manifest names) and add those the state lacks; for a home that lost `state.json` or was restored from a stale copy |
| `doctor` | `-backed-up` | `false` | record that the home was just copied, so later runs report whether that copy still holds the current witness |
| `pay <acct\|key> <sats>` | `-yes`, `-dry-run` | `false` | as above |
| `publish` | `-resume` | `false`, required | re-send the object leg for the current state |
| `publish` | `-facade URL` | the `facade` key | send to another facade, or a comma-separated list, for this run |
| `grant <store> <reader>` | `-release-only` | `false` | write the release alone, for a host to deliver; otherwise a delivery from this home |
| `grant`, `deliver <release>` | `-yes` | `false` | **enables the spend**: mine the delivery's anchor and hand the delivery over; without it the anchor is printed and nothing is sent |
| `grant`, `deliver <release>` | `-reader-data TEXT` | none | what the anchor commits to about the reader, salted; kept in `anchors/`, never on chain |
| `grant`, `deliver <release>` | `-out FILE` | under `releases/` or `deliveries/` in the home | where the file goes |
| `grant <store> borg:HALL:ORIGIN:GROUP`, `open <release>` | `-borg-hosts URL[,URL]` | the `borg_hosts` key | a borg group reader: the borg hosts its organization is read from |
| `grant <store> borg:HALL:ORIGIN:GROUP` | `-group-max-age BLOCKS` | `0`, the organization's own limit | refuse a group key whose epoch began more than this many blocks ago |
| `open <delivery> [address]` | the reader flags | | read the store the delivery grants, from the publisher's record |
| `grant`, `deliver`, `inbox` | `-messagebox URL` | the `messagebox` key | send the delivery to the reader's box; `inbox` takes this identity's deliveries from it |
| `domain-docs <handle@domain>` | `-host URL` | none, required | the overlay host's https base URL, as readers reach it; no path |
| `domain-docs <handle@domain>` | `-key HEX` | the home's identity | the identity key the handle resolves to |
| `domain-docs <handle@domain>` | `-out DIR` | `bfinger-site` | where `manifest.json` and `.well-known/metanet-handles/by-handle/<handle>.json` are written; an existing manifest is updated |
| `link list`, `link add\|remove <relation> <member>:<unit>` | the flags of `status` | | `add` and `remove` publish an update and send nothing without `-yes`; `list` reads the home ([user guide](user-guide.md#8-publishing-your-own)) |
| `serve-wallet` | `-listen ADDR` | `127.0.0.1:3301` | must be a loopback address |
| `init`, `receive <notice>` | none | | each answers `-h` and `help` without doing any work, as `doctor` does |

[examples.md](examples.md) shows the commands with their output, and
[self-host.md](self-host.md) uses `domain-docs`.

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | verified, or the command did what it was asked |
| `1` | refused or not found; the printed code says which |
| `2` | usage, configuration or transport failure |

A run never exits 0 on an answer it did not verify.

## In a container

The image is distroless and runs as `nonroot` (uid 65532), so the default home
is `/home/nonroot/.bfinger`. The image carries that directory, empty, owned by
`nonroot` with mode 0700, so a new named volume mounted there starts writable:

```console
$ docker run --rm -v bfinger-state:/home/nonroot/.bfinger \
    -e BFINGER_HEADER_URL=woc:main \
    ghcr.io/lightwebinc/bfinger alice@example.com -yes
```

- **Configuration** comes from `BFINGER_*` variables (`-e`, or `--env-file`
  for anything secret), from flags after the image name, or from a file named
  `config` in the state volume (elsewhere, name it with `-config`).
- **A bind mount** keeps the host directory's owner, so run as that owner and
  name the home, because a uid the image does not know has no home directory:
  `--user "$(id -u):$(id -g)" -v "$PWD/state:/state" -e BFINGER_HOME=/state`.
- **Addresses are seen from inside the container.** `127.0.0.1` is the
  container itself, so a service on the Docker host needs an address the
  container can reach, or `--network host`.
- **A publisher's home needs `BFINGER_HOST_ID`.** A container made again
  has a new host name and no machine identity, so the home's lease would
  refuse each new `docker run --rm`. Set `BFINGER_HOST_ID` to a value that
  stays the same for this home (for example `-e BFINGER_HOST_ID=publisher-1`
  or in the env file), and run once with `-take-lease` when an existing home
  first gets one ([owner-flow.md](owner-flow.md#one-host-at-a-time)).
- **`wallet = wire` and `serve-wallet` are loopback only**, which inside a
  container means the same container; a wire wallet on the Docker host needs
  `--network host`.

[user-guide.md](user-guide.md#running-in-a-container) has worked commands.

## The overlay host modules

`tm_finger` and `ls_finger` have no configuration of their own. The host loads
them with two of its settings, `OVERLAY_TOPICS` (must include `tm_finger`) and
`OVERLAY_MODULES` (the absolute path of the bundle). The `finger-host` image
sets both. [host/README.md](../host/README.md#deploying) covers building and
loading the bundle; [self-host.md](self-host.md) covers the image.

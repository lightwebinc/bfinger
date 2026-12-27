# The owner flow

What `bfinger` does on the publisher's side, in order, and what each step
leaves on disk. The transitions as diagrams are [flows.md](flows.md) 8 to 13;
the reader's side is [committed-record.md](committed-record.md) section 10;
every flag is in [configuration.md](configuration.md).

Reading needs no setting (`header_url` defaults to WhatsOnChain on the
network). Publishing needs a submit endpoint
(`facade`) and coin in the wallet; neither has a default. It needs no node:
on mainnet and testnet the settlement leg (`settle`) defaults to the public
arcade and the chain view (`chain`) to WhatsOnChain
([flows.md 13](flows.md#13-publishing-through-arcade-with-no-node)). A node is
an option for both, and on a regtest chain the leg, and usually the node, are
configured.

## Files under `~/.bfinger`

The directory is 0700 and every file bfinger writes in it is 0600.

| File | Holds |
| --- | --- |
| `config` | deployment addresses, `key = value` (yours to write) |
| `identity.json` | the identity root key (WIF) |
| `wallet.json` | the spendable outputs that pay fees (a `pool.json` from older versions is renamed on open) |
| `state.json` | what was last published, the witness, every funding tree |
| `known_keys` | the reader's pins |
| `journal/<seq>-<txid>.json` | one entry per transition attempt, written before either leg is sent |
| `successor/identity.json` | the next identity key, between `rotate` and the transition that promotes it |
| `identity-prev-<seq>.json` | a promoted predecessor, kept because the wallet still holds outputs locked to its fund key |
| `payments/<txid>.json` | a payment notice, what a messagebox would carry; for a payment through a bbox office, the sender's own record of it, which `reclaim` reads |
| `bbox/` | the state of bbox's publisher, which sends an envelope to an office |
| `private/<name>.json` | the store key of each private store published from here: what opens it |
| `carrier-keys/<key>.json` | a key a private store's carriers are published under, kept for the kill switch |
| `releases/`, `deliveries/` | envelopes `grant` and `deliver` wrote, each for one reader |
| `anchors/<txid>.json` | each delivery anchor this home mined, with the reader data and the salt that opens its commitment |
| `borg-groups.json` | the highest epoch seen of each borg group a store was granted to or opened for |
| `backup.json` | when the home was last recorded as backed up, and a hash of the witness that copy holds (`doctor -backed-up`) |
| `lock` | empty; the file the home's lock is taken on |
| `lease` | the host that uses the home ([One host at a time](#one-host-at-a-time)) |
| `known_keys.lock` | empty; the file the pin store's lock is taken on, beside the store wherever `known_keys` points |

The witness in `state.json` is the one secret that is not a key: with the key
it authorizes exactly one next transition, so it is never printed or served.

## One command at a time

Every command that spends from the home's coin or writes its state takes an
exclusive lock (`flock`) on the `lock` file before it opens the wallet: every
owner command but `doctor` and `domain-docs`, and `doctor -backed-up` too.
A second such command is refused at once, exit 2:

```console
$ bfinger status "back monday" -yes
bfinger: another bfinger command is using the home /home/alice/.bfinger (one at a time)
```

The coin and the state are files read whole and written back whole, so two
commands at once would each save what they read, and one would put back
coin the other spent. Lookups, `verify`, `keys`, `doctor` and `domain-docs`
read only and take no lock. The lock is the kernel's: it ends with the
process, so a crash never leaves a home locked.

`serve-wallet` holds the lock for as long as it runs, so every other
command that spends from that home or writes it (`fund`, `create`, `status`,
`pay`, `receive` and the rest) is refused until it is stopped; lookups,
`verify`, `keys`, `doctor` and `domain-docs` still run. The home that signs
through it is another home, with `wallet = wire`, and is not held.

The pin store has a lock of its own, `known_keys.lock` beside the store,
held only while a pin is written: the store is read again under it and the
one change made to what is there, so two lookups at once, or a lookup
beside `keys trust`, keep both pins. A lookup whose address was retired,
rotated or forgotten by another command while it ran writes nothing and
says to run it again.

## One host at a time

A home is used from one host at a time: two hosts would each spend what the
other already spent. The `flock` excludes commands on the same host only; it
does not reach across hosts on a shared tree (a network file system, a
synchronized folder). So the command that takes the lock also writes the
file `lease`, naming this host, and the lease stays when the command ends. A
command on another host is refused, exit 2, with the host that holds it:

```console
$ bfinger status "back monday" -yes
bfinger: homelock: the home /home/alice/.bfinger is leased to the host "laptop" (since 2026-01-01T12:00:00Z). ... run once with -take-lease to move the lease to this host
```

To move a home to another host (a new machine, or a restored backup):

1. Stop every command that uses it on the old host, `serve-wallet` included.
2. Bring the whole directory across (wait for the synchronized folder, or
   copy it).
3. Run the next command that takes the lock on the new host once with
   `-take-lease`, for example `bfinger -take-lease doctor -backed-up`.
   Later commands need no flag. Lookups and `doctor` read only and are not
   refused.

A host with no lasting identity of its own, above all a container (a new
host name each time it is made), sets `host_id` (`-host-id`,
`BFINGER_HOST_ID`) to a value that stays the same across restarts. A lease
taken under a `host_id` is that identity's alone, so the first run with a
new or changed `host_id` takes the lease with `-take-lease`. Set it in the
environment (`BFINGER_HOST_ID`, as the env file does) or in a config file
outside the home, never in the home's own `config`: that file moves with the
home, so every host that took the home would carry the same `host_id`, read
as one host, and the lease would refuse none of them. bfinger refuses a
`host_id` in the home's config (exit 2) unless `BFINGER_HOST_ID` or
`-host-id` replaces it.

The lease is a record, not an arbiter: two hosts that start on a home with
no lease in the same moment can both succeed, and on a tree that is copied
rather than shared a host sees the other's lease only once it has been
copied. The rules are bcommon's
[`homelock`](https://github.com/lightwebinc/bcommon/blob/main/docs/configuration.md#home-lock-homelock).

## Backing up the home

The home is a single point of failure: it holds the key, the coin and the
witness, and only the key and the coin can come back from anywhere else. A
backup is a copy of the whole directory, taken after **every** transition,
because each transition reveals the witness the previous record committed to.
A copy from before the latest transition holds a revealed witness: restored,
the next transition would reveal it a second time, every reader refuses that,
and the identity is frozen at its last record. Without the copy the result is
the same.

`doctor -backed-up` records that a copy was just taken (`backup.json`: the
time, the sequence, and a domain-separated hash of the witness, never the
witness). `doctor` then reports `backup current` while the recorded copy holds
the current witness, `backup STALE` once a transition has moved on, and, with
nothing recorded, the home path and sequence to copy. Each transition ends with
a reminder on stderr. The copy holds the identity key, so it needs the same
care as the home.

What survives a lost or stale copy: the key alone retracts every record
(`kill -recover`, below). Publishing again under the same identity does not;
that needs the witness.

## Commands

`init` creates the identity; `create`, `status`, `rotate` and `retire` publish
transitions; `kill` sweeps every funding tree; `publish -resume` re-sends the
object leg; `fund`, `pay`, `receive` and `reclaim` move coin; `link` shows
a unit of another application under the identity; `grant`, `deliver`, `open`
and `inbox` hand a private store to a reader; `domain-docs` writes the
domain's two documents; `serve-wallet` serves this home's wallet on loopback;
`doctor` reports. Flags are in
[configuration.md](configuration.md#owner-command-flags). Without `-yes` a
sending command builds and prints and sends nothing; with `funding = wallet`
that, and `-dry-run`, are refused, because the wallet broadcasts what it signs.
The wallet is bfinger's own, so no other tool can double-spend it.

## Coin into the wallet

`init` prints the fund address: a mainnet address when `network = main`, a
testnet one for `test` and `regtest`. Coin arrives four ways: `fund -txid`
for a mined payment to that address from any wallet, `fund -beef` for the
same payment handed over by the wallet as BEEF, `receive` for a BRC-29
payment from another bfinger user, and `fund -blocks`, which mines coinbase
(spendable after 100 blocks). Coinbase: only on a regtest chain you run
(development and tests).

```mermaid
flowchart TD
  IN["fund -txid TXID"] --> V{"TXID is 64 hex and header_url is set"}
  V -->|"no"| U["usage error, exit 2"]
  V -->|"yes"| SRC{"a chain view: chain, else asset, else woc:main or woc:test"}
  SRC -->|"none (regtest, no node)"| E1["error: configure chain = asset:URL"]
  SRC -->|"yes"| VIEW["the raw transaction and its proof, from WhatsOnChain or the node"]
  VIEW --> ID{"the answer is TXID and carries a proof"}
  ID -->|"no"| E2["error: unknown transaction, or not mined yet"]
  ID -->|"yes"| PROOF{"the proof verifies against the header source"}
  PROOF -->|"no"| E3["error, nothing added"]
  PROOF -->|"yes"| OUTS{"any output pays this home's fund script"}
  OUTS -->|"no"| E4["error naming the fund address"]
  OUTS -->|"yes"| ADD["add them to wallet.json with the transaction and its proof"]
  ADD --> SAY["imported, or already imported: exit 0"]
  %% The last node is an invisible spacer in the rightmost rank: the rendered
  %% viewer places its zoom and pan controls over the bottom-right corner.
  ADD ~~~ pad
  pad["&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;"]:::pad
  classDef pad fill:none,stroke:none,color:transparent
```

Every failure exits 2. The source is never trusted: its answer must be the
transaction asked for and its proof must hold against your own header source
([flows.md 2](flows.md#2-header-source)). No node is needed.

`fund -beef FILE` (or `-` for standard input) takes the payment as the BEEF
the user's wallet hands over and looks nothing up. A mined payment's proof
must hold against the header source. An unmined one is taken unless
`-unmined refuse` or `fund_unmined = refuse`, and only when it can mine as it
stands and every transaction it spends carries a proof the header source
holds and its scripts verify against them; its outputs go into `wallet.json`
marked unproven, and step 1 of the next transition collects the proof from the
chain view and makes them spendable.

## One transition, step by step

The shapes are [flows.md 6 to 9](flows.md#6-object-shapes); what follows is
the order and what each step leaves behind.

1. **Proofs first.** Collect the proof of anything published before it mined
   (token, trees, journal entries, held change) and publish each proven object
   again so hosts upgrade their copy. Skipped on a dry run.
2. **Funding tree**, when the current one has fewer spare outputs than the
   transition spends (one per carrier, stores included) or is under another
   identity (after a rotation): `-funding-count`
   outputs (default 16) of `-funding-sats` (default 1), plus change. Settled,
   recorded in `state.json` (`funding`, and appended to `trees`), then
   published.
3. **Record, carrier, token.** The carrier spends the next funding output at
   fee zero; its txid is `C`. The token spends the previous token (updates
   only) and one fee input, at the network's rate (`fee_rate`, 100 satoshis
   per 1,000 bytes by default) with a 100 satoshi floor.
4. **Journal entry**, then the settlement leg (`arcade:` by default, `arc:`,
   `rpc:` or `tcp:`).
   `proofs = wait` waits for the proof; `async` goes on once the leg reports
   acceptance (with `tcp:`, only when `funding = wallet`).
5. **State**, saved as soon as the token is settled: sequence, token,
   carrier, previous carrier, witness, funding index, body, and, while the
   token is unmined, its BEEF, which the next transition must carry. Saving
   before the object leg means a facade failure cannot leave a state that
   names a token already spent.
6. **Object leg**: any store carriers, the carrier's atomic BEEF (with its
   funding parent's proof, or its ancestry while unmined), then the token's, to
   the facade (to each facade, when `facade` lists several; an object counts
   once one took it, and each that missed it is named). A 200 that admits nothing is either already held or refused,
   so bfinger asks the lookup host (`host`, else the manifest's `ls_finger`)
   for the carrier or token: held is `DUPLICATE`, not held is an error. If a
   post fails, `publish -resume` re-sends them from the state.

## Rotation

`rotate -yes` writes `successor/identity.json` (or takes `-successor HEX`;
with `wallet = wire`, the wallet's identity), publishes a rotate record signed
by the current key, and marks the successor pending in `state.json`. The next
transition runs under the successor with a new funding tree; on success
`identity.json` becomes `identity-prev-<seq>.json` and the successor file
takes its place. Then serve the resolve document `rotate` printed; until then
readers refuse with `REFUSED-KEY` ([flows.md 10](flows.md#10-rotation)).

## Payments (BRC-29)

`pay` derives the destination from the recipient's identity key under
`[2, "3241645161d8"]` with a fresh prefix and suffix, settles an ordinary
payment, waits for its proof (from the broadcaster, then the chain view), and
writes `payments/<txid>.json` (sender key,
prefix, suffix, txid, output, atomic BEEF). Carry it to the recipient by hand
(no messagebox yet). `receive` verifies it against the recipient's own header
source and re-derives the key before adding it
([flows.md 18](flows.md#18-brc-29-pay-and-receive)).

When the recipient's record names a bbox office, `pay` sends the payment
inside an envelope to that office instead and does not broadcast it; the
recipient takes it with bbox, and `reclaim` puts the coin back if it was not
taken ([user-guide.md](user-guide.md#10-payments)).

## Signing

No command signs with a private key directly. Field signatures come from
`Derivation.Lock` and input signatures from `Derivation.Unlocker` (both in
`bcommon/pushdrop`) and the wallet's P2PKH unlocker, all through
`wallet.Interface`: the embedded `ProtoWallet`, or a remote wallet
with `wallet = wire`.

## Recovery

- `doctor` names any journal entry whose settlement or object leg failed, and
  what is still waiting for a proof.
- `publish -resume` rebuilds the current state's objects from `state.json` and
  re-POSTs them (after a failed object leg, to a host that lost them, or to
  seed another facade), safely repeatable. It never re-mints or
  re-settles (re-broadcasting a superseded sequence would fork the directory)
  and never reads the journal to decide what to send.
- A `fund -blocks` run that stopped between mining and adding:
  `fund -rescan -blocks N` (coinbase: only on a regtest chain you run,
  for development and tests). Any other payment to the fund address:
  `fund -txid`, or `fund -beef` with the wallet's BEEF.
- `kill -confirm KILL -yes`: one mined sweep per tree in `trees`, rotations
  included, every output used or not, published to the topic
  ([flows.md 11](flows.md#11-retire-and-kill)).
- `kill -confirm KILL -recover [address] -yes`: for a home that lost
  `state.json`, or was restored from a copy older than its latest tree. It
  asks the lookup host (`host`, else the address's manifest) for the
  identity's current outputs under every key the home holds, follows each
  record's `prev` back to the create (a rotation's earlier records are asked
  for under the key that published them) and each store's head and members,
  and reads the funding tree out of every carrier's BEEF. A tree is kept as
  far as its outputs are funding outputs under the key of the one a carrier
  spent; trees the state does not list are added to it, and the kill sweeps
  them all. Nothing the host says is trusted: a tree this home holds no key
  for is named and skipped, and a sweep of anything else fails at settlement.
  A tree minted and never spent by any carrier is not found, and neither is
  the tree of a private store under a key of its own: nothing a host holds
  ties it to the identity, which is the point. Those are swept from the state
  alone, so they are one more reason to keep the backup current.

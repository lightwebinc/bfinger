# Changelog

All notable changes. Versions follow [semantic versioning](https://semver.org);
until 1.0, a minor release may change the configuration.

## Unreleased

### Changed

- Pins bcommon v0.69.0 (was v0.60.0) and borg v0.17.0 (was v0.16.0), the
  latest releases of both.
- The TypeScript reference host (`host/Dockerfile`) is built on
  overlay-blueprints 0.5.2 (was 0.5.1): its GASP sync now completes a graph
  from a stored parent and never counts a spent sibling output as a coin.

## 0.16.2 - 2026-12-21

### Fixed

- Pins bbox v0.13.0 and borg v0.16.0, the versions overlay-engine pins; 0.16.1 has
  no release (its pin check failed). Carries 0.16.1's changes.

## 0.16.1 - 2026-12-21

### Fixed

- `wallet = wire` takes a desktop wallet's JSON interface
  (`wallet_url = json+http://127.0.0.1:3321`, BSV Desktop) as well as the
  wallet wire (`http://`), as bbox, blogs, bsecret and bstore do (bcommon
  `jsonwallet.Open`). When the configuration loads, `wallet_url` must be
  `http://` or `json+http://` (once) to a loopback host, with no user
  information in it; anything else is refused there, not first at dial.
  `auth+https://` (a remote wallet behind its gate) is intentionally not
  accepted yet.
- bcommon v0.60.0.

## 0.16.0 - 2026-12-20

### Added

- `tools/walletd -gate ADDR -policy FILE` serves the wallet past loopback,
  through a gate: TLS 1.3 on a pinned P-384 key, BRC-103 mutual
  authentication over BRC-104 inside it, and one decision per call by the
  policy file (bcommon v0.59.0 `walletgate`). Each caller key is listed
  with the BRC-43 permissions it holds, its spend ceilings per call and per
  UTC day (outputs plus an estimated fee), its calls per day and its action
  size. Every decision on a listed caller is a line in the hash-chained
  `receipts.log` in the home, written before the wallet is asked; refusals
  before a caller is known are counted and written every 30 seconds.
  walletd prints the `auth+https://` URL a service takes as its wallet
  setting. See [tools/walletd/README.md](tools/walletd/README.md).
- `walletd -new-caller-key FILE` writes a caller key for a service host.
- `walletd -call-timeout`, `-receipts-alarm` and `-receipts-rotate`: the
  gate's wait on the wallet, a size warning for the receipt log, and a
  crash-safe roll-over that carries the chain and the day's spend.
- `walletd -take-lease` and `-host-id`: the home is locked (bcommon
  `homelock`), so one walletd uses it at a time, on one host.

### Changed

- The gate bounds what it holds before a caller is known: headers, body
  size and read time, requests in flight overall and per address (an IPv6
  address counts as its /64), connections per address, and BRC-103
  sessions, kept only for listed callers. walletd waits for calls in
  flight before it closes the receipt log.
- walletd refuses a root key (`key.hex`) that others can read, or that is
  a symbolic link.
- `tools/walletd` pins bcommon v0.59.0. The `-listen` wire and the `-json`
  interface stay loopback only and do not pass the gate.

## 0.15.0 - 2026-12-20

### Added

- The reader checks a handle certificate (BRC-52, BRC-169 section 4.1) where
  the domain declares a certifier (`metanet.trust`), with bcommon's
  `resolve.CheckHandleCertificate`: a certificate the resolve answer carries
  must pass, and one whose revocation outpoint your own node shows spent is
  revoked. Either refuses the name as `REFUSED-KEY` before any host is asked.
  A lookup of a name with no certificate (or `{}`, or `null`) reads as
  before, with a one-line warning on standard error when the domain
  declares a certifier; `-json` reports `certificate`: `none`, `absent`,
  `signed` or `verified`, and `-l` prints it. Closes F12's reader half.
- `pay` and `grant` refuse a handle on a domain that declares a certifier
  unless its certificate is checked whole, revocation included (BRC-169
  section 4.2 rule 6): a certificate whose revocation could not be checked,
  and **no certificate at all**, which is what a stripped one looks like.
  `-allow-uncertified` takes the domain's word for one run. **Changed for
  users:** paying a handle at a domain that declares a certifier and issues
  no certificates (lightweb.net today) is refused by default; pay the
  identity key directly, or add `-allow-uncertified`.
- `-kill-check`, a reader flag: asks your own node (`asset`, or the `asset:`
  entries of `chain`; never `woc:` or any public index) whether the record's
  carrier's funding output was spent by a mined transaction other than the
  carrier, the owner's kill, and reports `REFUSED-KILLED` (exit 1, no store
  read, no record content reported). The spender is fetched and must spend
  the funding output, and its proof must verify against your headers. A
  spend not mined yet is noted in the trace, with a warning on standard
  error, and does not refuse; a node that cannot answer exits 2. Off by
  default. Closes F13.
- A private store can be granted to a borg group: `grant <store>
  borg:HALL:ORIGIN:GROUP -borg-hosts URL,URL` reads the group's current
  receiving key from its organization on the chain (borg's reader, your own
  headers and chain view, the organization's age limit and `-group-max-age`)
  and writes a group release, the store key sealed with bcommon `groupseal`
  and signed by the identity. Each member of that epoch opens it with
  `open FILE -borg-hosts URL,URL`; nobody else does, and the file names no
  member. A new envelope kind (`bfinger group release v1`), additive: a
  reader that predates it refuses the file. New config key `borg_hosts`.
  bfinger imports borg (v0.15.0) in one file, `cmd/bfinger/group.go`.
- A record can name its owner's bbox office (`-set office=NAME_SUFFIX`,
  checked against bbox's office grammar), and `pay` reads it: a recipient
  whose record names an office is paid inside an encrypted envelope to it,
  as bbox's specification section 10 has it. The payer never broadcasts the
  payment; the recipient internalizes it with bbox, until an hour before the
  envelope closes (24h by default, `-expires`, at least 2h). `-m` adds a
  message, `-office` names an office, `-broadcast` pays on chain as before.
  A recipient with no record, or no office, is paid on chain as before.
- `reclaim`: an hour after such an envelope closes, puts the payment's coin
  back in the pool when the chain view shows it unspent, mempool included,
  and records a payment the recipient internalized; every chain source
  configured must show the coin unspent. A payment whose coin was spent by
  anything else gives back what is left of it. Without `-yes` it lists and
  writes nothing. The payment's record is written before the envelope is
  sealed, so a run that stops part way can still be reclaimed.
- `grant` and `deliver` take `-office`: the delivery goes as an envelope's
  text to the reader's office, and `open` reads that text as it reads a
  delivery file.
- bfinger imports bbox (v0.10.1: `send`, `boxrec`) in one file,
  `cmd/bfinger/office.go`; `make deps-check` refuses any other importer.

**Changed for users:** `pay` to a name (or to a key, with `host` set) reads
the recipient's record first, and stops when it cannot be read, rather than
paying around an office the owner may have named; `-broadcast` skips the read.

## 0.14.0 - 2026-12-19

### Added

- `walletd -json ADDR` serves the BRC-100 HTTP JSON interface (the one a
  desktop wallet serves on port 3321) beside the wire, loopback only, so
  `json+http` wallet clients such as the borg command line use the same
  wallet on a private chain.

### Changed

- `deploy/engine`: the Go host image builds overlay-engine v0.33.3 (was
  v0.31.1), whose finger module is bfinger v0.13.1, and bheaderd v0.4.0
  (was v0.2.0). `HEADER_SOURCES` takes a fourth kind, `teranode=` (a
  Teranode node's asset service).
- Documentation: the Go host leads [docs/self-host.md](docs/self-host.md)
  as the host to deploy, the TypeScript host is marked frozen, and the
  header sources list every kind: `arcade:`, `bhs:`, `wallet:` and a host's
  own bheaderd (`chaintracks:http://127.0.0.1:8090/chaintracks/v2`).
- Pins bcommon v0.56.1 (was v0.51.0), the version overlay-engine pins, Go
  and TypeScript (`host/vendor`) alike. No API change reached bfinger.

### Fixed

- A `chaintracks:` header source now reads bheaderd: bcommon v0.51.0 expected
  every answer wrapped as `{status, value}` and refused bheaderd's bare
  answers (`header service: tip: status 200 ""`).

## 0.13.1 - 2026-12-16

### Fixed

- The arm64 images carried amd64 binaries: `finger-host:<version>-engine`
  (overlay-engine, bheaderd) and `bfinger:<version>`, through 0.13.0. The
  builder stage set defaults on `TARGETOS` and `TARGETARCH`, which replace
  the platform BuildKit passes, so every platform was built for amd64. The
  arguments are now declared without a value, the build fails if a binary's
  architecture is not its platform's, and the image publish checks each
  pushed platform's binaries.

## 0.13.0 - 2026-12-15

### Added

- A home is used from one host at a time. The lock is now bcommon's
  `homelock`: besides the `flock`, which excludes other commands on the
  same host, the first command that takes a home writes a lease naming its
  host, and a command on another host is refused until it is run once with
  `-take-lease`. A container sets `host_id` (`-host-id`,
  `BFINGER_HOST_ID`), a value that stays the same across restarts.
  `internal/homelock` is removed.

### Changed

- `deploy/engine`: the Go host image builds overlay-engine v0.31.1 (was
  v0.30.1). The finger module inside is bfinger v0.12.0. The host recovers
  a panic in a module, budgets `POST /submit` per client and runs catch-up
  rounds concurrently; the new settings and their defaults are in
  overlay-engine's configuration. A root the header daemon cannot confirm
  yet (above its tip, or a competing block at the tip) is answered "not
  yet" (503, sent again), not refused.
- `deploy/engine`: the image's header daemon is bheaderd v0.2.0 (was
  v0.1.3). `HEADER_SOURCES` takes a third kind, `woc=` (the WhatsOnChain
  API for one network, `https://api.whatsonchain.com/v1/bsv/main`), so a
  host can follow sources of more than one operator. Name several, run by
  different parties.

## 0.12.0 - 2026-12-15

### Changed

- bcommon v0.51.0 (was v0.50.0). Resolving a name refuses more addresses
  that are not public: the IPv6 discard prefix (`100::/64`), the dummy
  prefix (`100:0:0:1::/64`), IPv4-compatible (`::/96`) and IPv4-translated
  (`::ffff:0:0:0/96`) addresses, benchmarking (`2001:2::/48`), ORCHID
  (`2001:10::/28`), the second documentation prefix (`3fff::/20`) and
  segment routing SIDs (`5f00::/16`). `private_hosts` allows them as
  before.

### Added

- One command at a time uses a home. Every command that spends from the
  home's coin or writes its state (all owner commands but `doctor` and
  `domain-docs`; `doctor -backed-up` included) takes a lock on the file
  `lock` in the home before it opens the wallet, and a second one is
  refused (exit 2). Two commands at once could each write the coin back
  whole, and one would put back coin the other spent. Lookups, `verify`
  and `keys` take no lock. The lock is per host: do not use one home from
  two hosts at once.
- `serve-wallet` holds its home for as long as it runs; that home's other
  owner commands are refused meanwhile.

### Fixed

- Concurrent writers of the pin store no longer lose each other's pins.
  A lookup, `keys trust` and `keys forget` each saved the list they had
  read earlier, so the last one to save dropped what the others wrote, and
  could make a retired key active again. A pin is now written under a lock
  on `known_keys.lock`, to the store as it is at that moment. A lookup
  whose address was retired, rotated, forgotten or pinned to another key
  while it ran writes nothing and exits 2, saying to run it again.
- `init` with arguments is refused (exit 2) before the home is created; it
  used to ignore them.
- `deploy/engine`: a finger host on overlay-engine, the Go overlay host,
  as one compose file and the Dockerfile of its image (overlay-engine and
  the `bheaderd` header daemon, each built from its release). No database
  and no password; the image is named by digest, and the stack refuses to
  start without `HOST`, `FINGER_HOST_IMAGE` and `HEADER_SOURCES`. Every
  service runs with no capabilities, the host and the header daemon
  read-only; checkpoints go to a volume
  of their own. Catch-up between hosts works over IPv4 only. The
  TypeScript host stack (`deploy/compose.yaml`) is unchanged.
  [docs/self-host.md](docs/self-host.md), "The Go host".

## 0.11.1 - 2026-12-14

Go 1.27.5; no other change.

## 0.11.0 - 2026-12-09

### Changed

- bcommon v0.50.0 (was v0.40.0). Resolving a name now connects to public
  addresses only: a name comes from someone else, and must not point the
  reader at a host inside its own network. A domain served at a private
  address (a lab, an intranet) needs `private_hosts = true` or
  `-private-hosts`; without it the lookup is refused. An address in place
  of a domain (`alice@10.0.0.1`) is no longer a name; look up by identity
  key with `-host`.

### Added

- `private_hosts` (`-private-hosts`, `BFINGER_PRIVATE_HOSTS`), default
  `false`.

### Fixed

- A link check is bounded by what it reads off the network, counted as
  the bytes arrive from a host: connections, headers and answers, the
  answer carrying the linked record itself among them. One check reads at
  most 727,032 bytes (165,374 bytes of carriers, twice the largest `links`
  content, at the four bytes of text a host may spell one in, and 65,536
  for the rest), and the checks of one lookup read at most 2,908,128 bytes
  between them and run for at most 30 seconds. No byte past either figure
  is read, whatever a host sends, and a link reached with nothing left is
  not asked about. Calls to the header source are the reader's own and are
  not in the count. A check could fetch 16 MiB of a record a link chose,
  sixteen times a lookup, in answers of up to 64 MiB.
- A link reads `one-sided` only on proof: the linked identity's record
  verified, and what it signed says the link is not returned (no `links`
  store, a private one, one that does not name this identity, one that
  does not follow the grammar or declares more than a `links` content can
  hold, or a rotation or retirement). Anything a host can bring about
  reads `unchecked` with the reason: a record or a carrier it does not
  answer, answers twice or answers with another, hosts that disagree, and
  the bytes or the time running out. The proof is of the record the host
  served: a host that answers an older signed record, from before the
  link was returned, still brings about `one-sided`.
- A carrier of a store is asked for again, as the record is, when the
  hosts of a quorum differ in how many outputs they answer.
- A lookup that finds the store named `links` private says so (`links`
  line in `-l`, `linksNote` in `-json`) instead of showing no links and
  no reason.
- A private store named `links`, opened with `-open`, is no longer read as
  links: links are a public store.
- `docs/committed-record.md` said a `bfinger` unit is 66 lowercase hex
  characters; it is a compressed public key, beginning `02` or `03`, as
  0.10.0 reads and writes it. The text is corrected; the format did not
  change.
- `link add` and `link remove` say how to give a relation that begins with
  a hyphen (after `--`).
- `tools/walletd`: the wallet answers `getHeight` and `getHeaderForHeight`
  on the wire. It was built without the services its storage had, and
  refused both.

## 0.10.0 - 2026-12-08

### Added

- The `links` store: `bfinger link add|remove|list` shows units of other
  applications (a site, an office, another identity) under an identity, one
  line a link, in one public store. A reader prints each link `two-sided`,
  `one-sided` or `unchecked` (`-l`, and `links[]` in `-json`): a link counts
  only when the unit's own record names the identity back, which this tool
  checks between bfinger identities. The grammar and a test vector are in
  `docs/committed-record.md` section 5; the package `links` holds it and
  imports the standard library only. No host change.

## 0.9.4 - 2026-12-07

### Added

- The AWS template (`deploy/aws`) builds a dual-stack host: a fixed IPv6
  address beside the Elastic IP, optional Route 53 A and AAAA records, and
  the outputs `PublicIpv6` and `SecurityGroupId`.

### Changed

- Documentation: the host pages lead with the Go module on overlay-engine,
  mounted when `OVERLAY_MODULES` names `finger`.

## 0.9.3 - 2026-12-06

### Changed

- go-sdk v1.7.11 (was v1.7.8).

## 0.9.2 - 2026-11-25

### Changed

- The images are rebuilt on newer base images. No change to the command,
  the record or the host modules.

## 0.9.1 - 2026-11-24

### Changed

- go-sdk v1.7.8 (was v1.7.5), bcommon v0.40.0 (was v0.37.0).

## 0.9.0 - 2026-11-22

### Changed

- The TypeScript host modules move to `@bsv/sdk` 4.1.2 (was 2.7.1).
- bcommon v0.37.0 (was v0.35.1), in the Go module and as the vendored
  TypeScript package.

Older versions: [Releases](https://github.com/lightwebinc/bfinger/releases).

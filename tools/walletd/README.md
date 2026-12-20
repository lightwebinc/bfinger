# walletd

A BRC-100 wallet from the BSV wallet toolbox, served over the wallet wire on
loopback, so that bfinger with `wallet = wire` signs, funds and broadcasts
through a real wallet.

A separate Go module on purpose: the toolbox brings a dependency tree the
command must not carry, and the wire is the only thing the two share. The
`replace` lines in `go.mod` hold its transitive tree at versions that build
together, and Renovate leaves them alone. Move them by hand, with the toolbox:

- `kube-openapi`: to the commit the toolbox's own `go.mod` replaces it with.
- `quic-go`, `webtransport-go` and `go-libp2p`: as one set that builds. The
  toolbox's `go.mod` has no replace for them, so there is none to copy;
  `go build` decides.

```console
$ cd tools/walletd && go build -o walletd .
$ ./walletd
walletd: main wallet, identity 03…, serving the wire on http://127.0.0.1:3301
```

With `-json 127.0.0.1:3321` the same wallet answers both faces: bfinger over
the wire, and the borg command line and the other b-apps over JSON
(`json+http://127.0.0.1:3321`), so one wallet serves them all on a private
chain where no desktop wallet runs. Both are loopback only and carry no
authentication, and on them walletd has no permission layer: any local
process can spend, and the caller's originator is only a label in the log.
A caller on another machine uses the gate (below), never these. Both refuse
what a web page could send: a `Host` other than the loopback address and
port served, a `Sec-Fetch-Site` other than `none` or `same-origin`, and a
`Content-Type` other than `application/json` (the wire:
`application/octet-stream`). A body is bounded at 1 MiB (32 MiB for
`createAction` and `internalizeAction`) and read within two minutes. A
refused call answers generic text; the detail is in walletd's log.

On `main` and `test` the toolbox uses its default public services. For a
private chain, `-network tstn -arcade http://192.0.2.10:8080` points it at
an Arcade installation and its chaintracks instead.

| Flag | Default | Meaning |
| --- | --- | --- |
| `-dir` | `~/.bfinger-walletd` | the home: the root key (`key.hex`, generated at 0600 on first run), the SQLite storage, and with `-gate` the gate's TLS key and receipt log |
| `-take-lease` | off | take the home's lease from another host (see "The home") |
| `-host-id` | none | this host's identity for the lease, for a host with none that lasts, such as a container |
| `-gate` | none | `host:port` to serve the gate on, any address (see "The gate") |
| `-policy` | none | the gate's policy file; `-gate` refuses to start without one |
| `-new-caller-key` | none | write a new caller key to this file at 0600, print its public key, and exit |
| `-listen` | `127.0.0.1:3301` | loopback only; the wire carries no authentication |
| `-json` | none | loopback only: serve the BRC-100 HTTP JSON interface too, the one a desktop wallet serves on `127.0.0.1:3321`, for applications that take a `json+http://` wallet URL |
| `-network` | `main` | `main`, `test`, `ttn` or `tstn` |
| `-arcade` | none | `tstn`: the Arcade base URL, for broadcast and merkle proofs |
| `-chaintracks` | `<arcade>/chaintracks` | `tstn`: the go-chaintracks v2 base URL, without `/v2` |

On `tstn` the wallet talks to nothing but Arcade and chaintracks: there is no
block explorer on a private chain, so there is nothing else to configure.

## The home

The `-dir` directory holds the root key and the wallet's record of what it
spent, so one walletd at a time uses it, as every b-app's home (bcommon
`homelock`): a second walletd on the same host is refused while the first
runs, and a walletd on another host that shares the directory (a network
file system, a synchronized folder) is refused by the home's lease, which
names the host that uses it. Moving the home to another host is one
explicit act, `-take-lease`, given only when nothing on the old host uses
it any more. In a container, whose host name is new each time, pass
`-host-id` with the instance's lasting name.

## The gate

The wire and the JSON interface stay on loopback. A service on another
machine (a provider, a web node, a payee) reaches the wallet through the
gate, so that its own host holds no key that spends:

| Layer | What it does |
| --- | --- |
| TLS | TLS 1.3 only, key exchange on P-384 only, an AES-GCM suite. The gate's key is ECDSA P-384, self-issued, made on first use (`gate.key` at 0600, `gate.crt`). A client trusts it by its pin, the SHA-384 of its public key, and no authority |
| BRC-103 over BRC-104 | each side proves its identity key by signing the other's nonce; every request and answer is signed. The gate signs as the wallet's identity key, the client as its **caller key**. A request without these headers, with a signature that does not verify, or with a nonce already used (a replay) is refused before it reaches the wallet |
| Policy | default deny: each call is named as a permission from its BRC-43 terms (bcommon `walletgate`), and the caller key must hold every permission the call asks, listed in full in `-policy`. `createAction` is held to the caller's ceilings, per call and per UTC day, on the satoshis its outputs carry |
| Receipts | every decision, allowed or refused, is a line in `receipts.log` in the home, written and synced before the wallet is asked; an allowed call writes a second line with the SHA-384 of the answer before the answer leaves. Each line names the SHA-384 of the line before it. A log that cannot be written refuses the call, and walletd will not start on a log whose chain is broken |

On the service host, make a caller key and give its public key to the
wallet's operator:

```console
$ walletd -new-caller-key /etc/svc/caller.key
02…
```

The policy names it and what it may do:

```json
{"callers": [{"key": "02…", "name": "web-1",
  "allow": ["wallet:getPublicKey:identity", "wallet:createSignature:1:bdns fund", "wallet:createAction"],
  "spend_per_call": 10000, "spend_per_day": 1000000}]}
```

```console
$ ./walletd -gate 0.0.0.0:3443 -policy policy.json
walletd: serving the gate on auth+https://0.0.0.0:3443/?identity=03…&key=CALLER_KEY_FILE#9f…
```

The service takes the printed URL as its wallet setting, with its host in
place of `0.0.0.0` and its caller key's path in place of `CALLER_KEY_FILE`; bcommon's
`jsonwallet.Open` reads it. Two pins, comma-separated, carry a TLS key
rotation: add the next pin to every client, then change the gate's key.
The permission names are in bcommon's `walletgate` package documentation
(`wallet:<call>:<level>:<protocol>`, with the counterparty at level 2,
`wallet:<call>:basket:<basket>`, `wallet:getPublicKey:identity`, and
`wallet:<call>` for a call with no terms). Bind the gate only to the
addresses the service hosts reach: a stolen caller key is worth what its
grants and ceilings allow until its line is removed from the policy and
walletd restarted.

## On a devchain

A b-app's `devchain` (bcommon's local stand-in chain) is an Arcade and a
chaintracks v2 service of its own, from the bcommon release that adds the
chaintracks routes, so walletd runs on it with only `-arcade`, and
`devchain fund` pays it coin:

```console
$ devchain -listen 127.0.0.1:8080 &
$ ./walletd -network tstn -arcade http://127.0.0.1:8080/arcade &
$ devchain fund -wallet http://127.0.0.1:3301 -sats 100000000
paid 100000000 sat to the wallet of 02… in 98c7…, mined at height 801; the wallet took it
```

`fund` hands walletd a mined BRC-29 payment to its identity key, which it
takes by `internalizeAction` into its default basket. Every transaction
walletd sends is mined at once; the action reads `completed` after the
wallet's next proof check, within a minute. Nothing on a devchain is money.
The chain's journal (`-journal`) keeps what `fund` paid, not what walletd
spent since, so start walletd with a fresh `-dir` whenever the chain
restarts. The routes and the headers are in bcommon's
[docs/devchain.md](https://github.com/lightwebinc/bcommon/blob/main/docs/devchain.md).

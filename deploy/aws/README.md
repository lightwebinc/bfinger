# A finger host on AWS

One CloudFormation stack: a small dual-stack VPC, one arm64 instance with
Docker, an Elastic IP and a fixed IPv6 address, optional Route 53 records (A
and AAAA), and SSH from one address (Session Manager always works). About USD 10 a month in us-east-2 as of 2026
(t4g.micro, 16 GiB gp3, one public IPv4). Delete the stack and it is gone.

```mermaid
flowchart LR
  R["readers and publishers"] -->|"HTTPS, port 443"| E["Elastic IP<br/>DNS name"]
  E --> I["t4g.micro<br/>caddy, finger-host, mysql"]
  O["operator"] -->|"SSH, port 22, from one address,<br/>or Session Manager"| I
  I -->|headers| W["header source<br/>woc:main"]
  %% The last node is an invisible spacer in the rightmost rank: the rendered
  %% viewer places its zoom and pan controls over the bottom-right corner.
  I ~~~ pad
  pad["&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;<br/>&nbsp;"]:::pad
  classDef pad fill:none,stroke:none,color:transparent
```

## Deploy

```console
$ curl -fsSLO https://github.com/lightwebinc/bfinger/releases/latest/download/finger-host.yaml
$ aws cloudformation deploy --stack-name finger --capabilities CAPABILITY_IAM \
    --template-file finger-host.yaml --parameter-overrides \
    HostName=finger.example.com HostedZoneId=Z0123456789ABC \
    "SSHPublicKey=$(cat ~/.ssh/id_ed25519.pub)" SSHFrom=203.0.113.7/32 \
    ComposeUrl=https://github.com/lightwebinc/bfinger/releases/latest/download/compose.yaml
$ aws cloudformation describe-stacks --stack-name finger --query 'Stacks[0].Outputs'
```

With `ComposeUrl` set, the instance starts the stack of
[docs/self-host.md](../../docs/self-host.md) on first boot, in `/opt/finger`,
with a generated `.env` (the host name, the header source, and a random admin
token and database password). Caddy fetches the certificate once DNS points
at the instance, which the Route 53 records do within minutes. The IPv6
address is `::10` in the subnet's /64, held by the network interface, so it
stays when the instance is replaced.

| Parameter | Default | |
| --- | --- | --- |
| `HostName` | none | the host's DNS name |
| `HostedZoneId` | empty | Route 53 zone for the A and AAAA records; empty to manage DNS yourself (the outputs `PublicIp` and `PublicIpv6` are the values) |
| `SSHPublicKey`, `SSHFrom` | empty | an OpenSSH public key and the one CIDR allowed to port 22; empty opens no port |
| `InstanceType` | `t4g.micro` | 1 GiB plus 2 GiB swap runs the stack; `t4g.small` for a busier topic |
| `ImageParameter` | Amazon Linux 2023 arm64 | the x86_64 path with an x86 instance type |
| `VolumeSize` | `16` | GiB of gp3 |
| `Headers` | `woc:main` | the host's header source |
| `ComposeUrl` | empty | the compose file to start; empty installs Docker only |

Another service on the same host (a DNS server, say) opens its ports with
its own `AWS::EC2::SecurityGroupIngress` rules on the output
`SecurityGroupId`, so this template stays as released.

## Operate

```console
$ ssh ec2-user@<PublicIp>
$ cd /opt/finger && docker compose ps && docker compose logs --tail 20 host
$ docker compose pull && docker compose up -d        # update to the pinned images
```

To catch up from another host, add `SYNC_PEERS=tm_finger=https://other.example.net`
to `/opt/finger/.env`, `docker compose up -d`, then trigger the sync as
[docs/self-host.md](../../docs/self-host.md) shows. Records live in the
database volume on the instance's disk; a new instance fills itself again
from a peer, or the owner re-sends with `bfinger publish -resume`.

## Remove

```console
$ aws cloudformation delete-stack --stack-name finger
```

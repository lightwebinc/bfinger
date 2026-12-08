# Changelog

All notable changes. Versions follow [semantic versioning](https://semver.org);
until 1.0, a minor release may change the configuration.

## Unreleased

### Fixed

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

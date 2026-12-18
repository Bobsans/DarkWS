# DarkWS release and compatibility policy

## Which versions must match?

All official packages ship together with the same SemVer release number, including
unchanged packages. The [release manifest](../version.json) also records two
independent major.minor versions.

| Manifest key | Applies to | Decides |
| --- | --- | --- |
| `version` | NuGet, npm and Go releases | Public API and package upgrade guidance |
| `protocol` | [WebSocket](websocket.md) | Client and server interoperability |
| `redisProtocol` | [Redis](redis.md) | Broadcast interoperability between server instances |

Compare the relevant protocol on both sides. A newer client can use an older
server and an older client can use a newer server within the same protocol major.
Both support the baseline and features through the lower minor. Application
actions, authentication policies and payload schemas must also agree.

The 1.0 specifications describe the existing wire formats. They do not certify
every historical package. For example, the request format changed in DarkWS 4.0
and Redis target 4 requires servers with group union support (DarkWS 5.0 or later).

## Choosing a version

| Change | Shared release | Affected protocol |
| --- | --- | --- |
| Compatible bug fix or performance improvement | Patch | Unchanged |
| New SDK API with compatible behavior | Minor | Unchanged |
| Optional wire extension | Minor | Increment minor |
| Breaking public API change in any SDK | Major | Unchanged if the wire format is preserved |
| Breaking change to a required message or its meaning | Major | Increment major and reset minor to zero |

During a prerelease cycle apply these rules relative to the last stable release.
A Redis-only change leaves the WebSocket protocol untouched and vice versa.

## Rolling upgrades

1. Preserve the existing connection startup. The baseline requires no version
   exchange. Never reject a peer based on its package version.
2. Keep extensions disabled until support is known from deployment configuration
   or a mutually supported capability mechanism. With unknown peers use the
   baseline. A client on 1.2 talking to a 1.0 server must still handle 1.0 calls.
3. Enable a Redis extension only when every subscriber on the channel supports
   it. Never degrade an unsupported exclusion into a broader broadcast.
4. Across protocol majors require explicit support for a common version.
   During migration serve separate endpoints or use a dual-version server.
   Isolate incompatible Redis traffic on separate channels.

## Verification and roadmap

Keep examples in [test-vectors](test-vectors) language-neutral. Their version
fields are fixture metadata and never go on the wire. CI checks the manifest
against packages, specification headings and fixtures. The .NET server tests
replay the WebSocket transcript and round-trip the Redis envelopes.

Before claiming support for a new implementation, exercise each supported
client against each server, in both upgrade directions with the previous
supported release. Check session changes, out-of-order replies, errors, null
versus absent data, heartbeats and reconnects. For Redis, publish from each
implementation to the other and verify routing, deduplication and exclusions.

The [Go client and server](../go/README.md) share one module under `go/`.
The [Go Redis adapter](../go/README.md#redis-and-mixed-clusters) shares the
same protocol and literal channel with ASP.NET Core. Both implementations
check the shared Redis fixtures and exchange live broadcasts in CI.
Use `go/vX.Y.Z` on the same commit
as `vX.Y.Z`. For major versions 2 and above include the major suffix in the
module path (for example `github.com/Bobsans/DarkWS/go/v5`). A shared major
bump therefore requires updating Go imports even for an unchanged Go API.
The release workflow verifies the tags, and the version scripts check the
module path against the release major.

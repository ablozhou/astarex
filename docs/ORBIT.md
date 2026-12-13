<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# Orbit: Object Routing Based on Immutable Topology

English · [简体中文](ORBIT_CN.md)

## 1. Overview

**Orbit (Object Routing Based on Immutable Topology)** is Astarex's client-side placement and addressing algorithm. Given an object's content identifier (CID), a versioned, immutable, signed pool map (StarMap) and a storage policy, it returns an ordered set of destination pools. A laptop and a cloud writer can independently select the same two providers for hot data when given identical inputs. Neither needs to ask a placement service to allocate each object.

Suppose 8 TB of existing data lives on a NAS and S3. Adding an R2 pool with lower egress costs should let today's writes use it while yesterday's snapshots remain readable in place. Recomputing old locations from today's weights could direct a reader to an empty pool. Moving the old objects to match the new scores would incur transfer costs.

Orbit uses weighted rendezvous hashing (HRW) to plan new writes. At commit time Astarex records the pools where the write actually succeeded, together with the map version. This lets operators choose when to migrate old data. The same records let `Locate()` estimate how much of a file a worker can read in each region. Retiring a pool requires accounting for objects and snapshots that still reference it, and keeping referenced maps available.

### 1.1 Relationship to Ceph CRUSH and IPFS

| Question | Astarex / Orbit | Ceph / CRUSH | IPFS |
| --- | --- | --- | --- |
| What is chosen on write? | Target pools among configured NAS and object stores, optionally in distinct providers. | A RADOS object maps to a placement group (PG). CRUSH maps the PG to OSDs using weights, hierarchy and failure-domain rules. | A CID identifies content. Nodes may store, cache or pin it and advertise that they can provide it. |
| How does a reader find data? | Resolve the account root and index, then resolve confirmed pool IDs with the recorded map version. | The client uses the cluster map to locate the OSDs responsible for a PG. The cluster tracks its acting set. | Given a CID, content routing can discover providers. A reader fetches blocks and verifies them against their CIDs. |
| What happens when capacity is added? | The new pool participates in future placement decisions. Existing references keep their recorded locations. | A new OSD can change the target set for some PGs. The cluster rebalances data as needed. | Another node may acquire and advertise the same content under the same CID. |

When an astarex pool uses Ceph RGW as its backend, Orbit decides whether to write a replica to that pool. Ceph then uses CRUSH to select the underlying OSDs according to weights and failure-domain rules. The recorded astarex pool ID can remain unchanged as the Ceph cluster expands. [CRUSH maps](https://docs.ceph.com/en/latest/rados/operations/crush-map/) · [PGs and rebalancing](https://docs.ceph.com/en/latest/architecture/dynamic-cluster-management/)

IPFS also distinguishes content identity from provider discovery. A Kademlia DHT lookup by multihash can find a provider record. A peer storing that record and a peer serving the block may be different machines. Orbit ranks pools to receive the actual object, and the commit records successful copies. For a stable name pointing to changing content, the closer IPFS analogy is IPNS. Astarex publishes directory commits through an account root. The two systems have their own identifier encodings and protocols. [IPFS CIDs](https://docs.ipfs.tech/concepts/content-addressing/) · [Provider records](https://docs.ipfs.tech/concepts/dht/) · [IPNS](https://docs.ipfs.tech/concepts/ipns/) · [Pinning](https://docs.ipfs.tech/concepts/persistence/)

### 1.2 Resolving an address

A new device opening `ax://andy@abloz.com/data/sales.parquet` must locate Andy's directory, identify the objects in this file version and find the pools that hold them.

| Lookup | Input | Result |
| --- | --- | --- |
| Domain and account | Bootstrap information and domain-signed account record | Topology version, fixed `home_pool_id` and primary-handover `epoch` |
| Directory tree | `index/<user_hash>/root.json` on the primary | Current immutable commit and tree reference. A snapshot read starts from a specified commit. |
| File version | Path lookup through the index | Inline bytes, a Pack record or an ordered chunk manifest |
| Physical object | CID, write-time `starmap_version` and confirmed `pool_ids` | Adapter and endpoints from the matching StarMap, then object access by CID |

Each client resolves these references. A cold start requires bootstrap, root and index reads. A later read of the same URI may see a newer commit. Pin the input commit or snapshot when a job needs reproducible data.

## 2. Selecting write targets with weighted rendezvous hashing

`SelectPools(key, sm, policy)` returns targets in priority order. The placement key is the chunk CID for striped data or the Pack CID for files packed together. The current Go implementation applies the following steps.

1. **Filter.** Exclude nonpositive weights and, by default, ephemeral pools. Require an exact match for a specified compliance zone and every role in `RequiredRoles`. Try `PreferredTier` first. Relax the tier only when that pass yields zero candidates. If the preferred tier contains eligible pools but too few failure domains, selection fails.
2. **Score.** Hash the raw key bytes, one ASCII colon (`0x3a`) and the raw pool ID bytes with BLAKE3. Interpret the first eight digest bytes as an unsigned big-endian integer $x$.

   ```go
   u := (float64(x) + 0.5) / math.Exp2(64)
   score := float64(weight) / -math.Log(u)
   ```

   Raising a pool's weight increases its score for each key and its chance of winning across many keys. A lower-weight pool can still win for a particular key. The map version selects the input topology and is omitted from the hash. Adding a pool alone preserves the relative scores of existing pools.
3. **Rank and select.** Sort by descending score, breaking exact ties by ascending pool ID byte order. With `CrossCloud=true`, skip a provider already selected, even in a different region. Stop at `Replicas`, treating a nonpositive count as one.
4. **Return the plan.** No eligible candidates yields `ErrNoEligiblePools`. Too few eligible pools or distinct providers yields `ErrInsufficient`. The caller writes to the selected pools and records confirmed copies. For a fixed policy, selection scans $P$ pools, hashes the $M$ eligible candidates and sorts them in $O(M\log M)$ time.

## 3. Worked example with two chunks

Split an 8 MiB `sales.parquet` into two 4 MiB chunks. The illustrative keys are the literal strings `cid-abc` and `cid-def`; real writes use actual CIDs. The four pools come from the Go router test. All have the `hot` role. Request two cross-provider replicas with no preferred tier.

| Pool ID | Provider / region | Weight | Chunk A: `cid-abc` | Chunk B: `cid-def` |
| --- | --- | ---: | ---: | ---: |
| `r2-1` | cloudflare-r2 / wnam | 100 | 123.472 | 137.617 |
| `r2-2` | cloudflare-r2 / enam | 100 | **522.840** | 59.318 |
| `nas-1` | private-nas / home | 200 | 62.153 | **171.718** |
| `s3-1` | aws-s3 / us-west-2 | 100 | **284.374** | **176.648** |

For A on `r2-2`, the input is `cid-abc:r2-2`. Its digest starts with `d36f2e8c0cc1e2ad`, producing a score of about 522.839967. Sorting uses the unrounded value.

A selects `r2-2, s3-1`. B selects `s3-1, nas-1`. If A needs three cross-cloud copies, the scan order is `r2-2, s3-1, r2-1, nas-1`. It skips the second Cloudflare pool and selects the NAS. Four cross-cloud copies cannot be placed across these three providers.

After both writes are confirmed, the commit's logical half-open byte ranges are:

| File interval | CID | Write-time map | Confirmed pool IDs |
| --- | --- | --- | --- |
| [0, 4 MiB) | `cid-abc` | v1 | `r2-2, s3-1` |
| [4 MiB, 8 MiB) | `cid-def` | v1 | `s3-1, nas-1` |

The writer persists the manifest, index pages and commit, then publishes the account root by compare-and-swap (CAS). A conflict triggers a merge against the latest commit and a retry. The root update makes the file visible in the current directory. Policy-specific acknowledgement conditions are in Architecture §3.2.

## 4. Reading from another device

Resolve the domain and account, read the signed account record, then fetch the current root from its `home_pool_id`. Find `data/sales.parquet` in the referenced tree. Its layout determines the next I/O.

```mermaid
flowchart TD
    ENTRY["File entry in current commit"] --> KIND{"Layout"}
    KIND -->|Inline| INLINE["Read bytes from index page"]
    KIND -->|Packed| PACK["Read Pack reference and record range"]
    KIND -->|Striped| CHUNKS["Select overlapping chunk references"]
    PACK --> POOLS["Resolve confirmed pools in recorded map"]
    CHUNKS --> POOLS
    POOLS --> READ["Fetch and verify a reachable copy"]
```

The last 1 MiB overlaps only B. Its v1 reference offers `s3-1` and `nas-1`. The physical transfer size depends on compression and verification boundaries. After verification the reader returns the requested logical bytes. If one replica is offline, try another confirmed copy. If all are unavailable, return a read failure.

## 5. Topology changes and compute locality

**Adding or reweighting pools.** New writes can use v2 while the example's existing references keep v1. Preserve referenced maps and reachable copies. To retire a pool, copy and verify the objects, commit the new locations, and account for snapshots and recovery records that still refer to the old pool.

**Moving the account primary.** Data weights do not change `home_pool_id`. Fence the old root, verify its final commit on the destination, then publish a signed account record with a higher `epoch`. Clients rediscover the primary on an epoch mismatch or a fenced root.

**Scheduling.** `ComputeLocationHint` groups confirmed logical ranges by `provider:region`, merges overlaps within each group, and divides covered bytes by file size. AWS covers both chunks (100%). Cloudflare enam and the home NAS each cover one (50%). Coverage across regions can exceed 100%. The highest-coverage location supplies `PrimaryRegion`, with location-key byte order breaking ties. The scheduler checks access, connectivity and cost before dispatching work.

## 6. Implementation and verification

- **Router.** The package implements `Score`, `SelectPools`, `ComputeLocationHint` and an injectable `LocatorFunc`. Run `go test ./pkg/orbit -v` to check deterministic ordering, provider separation and replica coverage. [Router](../pkg/orbit/router.go) · [Tests](../pkg/orbit/router_test.go)
- **Integration.** `Router.Locate(uri)` delegates to its configured locator and fails if none was provided. The fabric client resolves index entries and calls `ComputeLocationHint`. A manifest spanning multiple map versions needs its references resolved against their respective versions before aggregation. HTTP account discovery uses `/.well-known/astarex/accounts/<user_hash>.json`. [Fabric client](../pkg/fabric/client.go) · [Discovery](../pkg/starmap/discovery.go) · [Architecture](ARCHITECTURE.md)
- **Cross-language compatibility.** The digest prefix and pool ordering above are compatibility vectors. The Go implementation adds a half-unit offset to the architecture's mathematical formula and uses `float64`. Near the upper endpoint the conversion can round to `u == 1`. A stable cross-language specification needs to define that endpoint, near ties and additional test vectors.

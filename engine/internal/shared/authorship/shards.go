package authorship

import (
	"hash/fnv"
	"maps"
	"path"
	"runtime"
	"sync"
)

// projectIndexes are the answers that take a walk over the whole project. Each is worked out once, by the first shard
// that asks, on the judge the shards were made from.
type projectIndexes struct {
	outputs       func() *writtenFiles
	statedFolders func() map[string]bool
}

func newProjectIndexes(judge *Judge) *projectIndexes {
	return &projectIndexes{
		outputs:       sync.OnceValue(func() *writtenFiles { return findWrittenFiles(judge.inventory(), judge.text, runtime.GOMAXPROCS(0)) }),
		statedFolders: sync.OnceValue(judge.configStatedFolders),
	}
}

// minShardedFindings is how many open findings are worth the reading that shards repeat.
const minShardedFindings = 200

// maxShards bounds that reading: every shard works out the folders above its files for itself.
const maxShards = 8

// shardsFor returns the judges to divide the findings among, by shardOf. A judge only keeps what it worked out, never
// how it got there, so the answers do not depend on the division. No two goroutines use one judge, and this one is left
// to the project indexes while its shards work.
func (copies *Judge) shardsFor(findings, workers int) []*Judge {
	count := min(workers, maxShards, runtime.GOMAXPROCS(0))
	if copies.shards == nil && (findings < minShardedFindings || count < 2) {
		return []*Judge{copies}
	}
	if copies.shards == nil {
		// What nearly every judgement needs is shared as it is, because nothing changes it later.
		copies.identity()
		copies.filesByName()
		copies.filesBelow(".")
		for range count {
			copies.shards = append(copies.shards, copies.shard())
		}
		return copies.shards
	}
	for _, shard := range copies.shards {
		maps.Copy(shard.stated, copies.stated)
		maps.Copy(shard.regions, copies.regions)
	}
	return copies.shards
}

// shard is a judge of the same project that knows what this one knows and keeps what it learns to itself.
func (copies *Judge) shard() *Judge {
	shard := *copies
	shard.shards, shard.recent = nil, nil
	shard.reasons, shard.stated, shard.origins = maps.Clone(copies.reasons), maps.Clone(copies.stated), maps.Clone(copies.origins)
	shard.licensed, shard.vendorDumps, shard.folders = maps.Clone(copies.licensed), maps.Clone(copies.vendorDumps), maps.Clone(copies.folders)
	shard.independent, shard.importPaths, shard.unserved = maps.Clone(copies.independent), maps.Clone(copies.importPaths), maps.Clone(copies.unserved)
	shard.snapshotSites, shard.documented, shard.entries = maps.Clone(copies.snapshotSites), maps.Clone(copies.documented), maps.Clone(copies.entries)
	shard.copied, shard.installations, shard.beyond = maps.Clone(copies.copied), maps.Clone(copies.installations), maps.Clone(copies.beyond)
	shard.manifests, shard.attributions, shard.notices = maps.Clone(copies.manifests), maps.Clone(copies.attributions), maps.Clone(copies.notices)
	shard.snapshots, shard.regions, shard.vendoredSources = maps.Clone(copies.snapshots), maps.Clone(copies.regions), maps.Clone(copies.vendoredSources)
	shard.signedModules, shard.templates, shard.savedTrees = maps.Clone(copies.signedModules), maps.Clone(copies.templates), maps.Clone(copies.savedTrees)
	return &shard
}

// shardOf keeps the files of a folder together, because most of what a judge keeps is about folders.
func shardOf(file string, shards int) int {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(path.Dir(file)))
	return int(hash.Sum32() % uint32(shards))
}

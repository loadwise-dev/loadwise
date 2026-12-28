package machine

import (
	"testing"
	"testing/fstest"
)

func file(content string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(content)}
}

func TestCgroupMemory(t *testing.T) {
	const gib = 1 << 30
	cases := []struct {
		name                    string
		mount                   fstest.MapFS
		membership              string
		wantLimit, wantHeadroom uint64
	}{
		{"no limit", fstest.MapFS{"a/memory.max": file("max\n")}, "0::/a", unlimited, unlimited},
		{"v2 own group, not the root", fstest.MapFS{
			"user.slice/run.scope/memory.max":     file("4294967296\n"),
			"user.slice/run.scope/memory.current": file("3221225472\n"),
			"user.slice/run.scope/memory.stat":    file("anon 1\ninactive_file 1073741824\n"),
		}, "0::/user.slice/run.scope", 4 * gib, 2 * gib},
		{"v2 parent binds the child", fstest.MapFS{
			"a/memory.max":       file("2147483648"),
			"a/memory.current":   file("1073741824"),
			"a/b/memory.max":     file("4294967296"),
			"a/b/memory.current": file("0"),
		}, "0::/a/b", 2 * gib, gib},
		{"container without a namespace", fstest.MapFS{
			"memory.max":     file("2147483648"),
			"memory.current": file("0"),
		}, "0::/docker/0123", 2 * gib, 2 * gib},
		{"v1", fstest.MapFS{
			"memory/docker/memory.limit_in_bytes": file("2147483648"),
			"memory/docker/memory.usage_in_bytes": file("1073741824"),
			"memory/docker/memory.stat":           file("total_inactive_file 536870912\n"),
		}, "12:cpu,cpuacct:/docker\n11:memory:/docker", 2 * gib, 1.5 * gib},
		{"usage above the limit", fstest.MapFS{
			"memory.max":     file("1073741824"),
			"memory.current": file("2147483648"),
		}, "0::/", gib, 0},
	}
	for _, c := range cases {
		limit, headroom := cgroupMemory(c.mount, c.membership)
		if limit != c.wantLimit || headroom != c.wantHeadroom {
			t.Errorf("%s: cgroupMemory = %d, %d; want %d, %d", c.name, limit, headroom, c.wantLimit, c.wantHeadroom)
		}
	}
}

func TestMemoryOfThisMachine(t *testing.T) {
	if TotalMemory() == 0 {
		t.Error("the total memory of this machine is unknown")
	}
}

func TestStatValueReadsMeminfo(t *testing.T) {
	mount := fstest.MapFS{"meminfo": file("MemTotal:       100 kB\nMemAvailable:    42 kB\n")}
	if value := statValue(mount, "meminfo", "MemAvailable:"); value != 42 {
		t.Errorf("statValue = %d; want 42", value)
	}
}

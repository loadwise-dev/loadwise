package sharedcore

import "testing"

func TestNodePath(t *testing.T) {
	joinCases := []struct{ got, want string }{
		{nodeJoin("/a/b", "../c"), "/a/c"},
		{nodeJoin("src", ""), "src"},
		{nodeJoin("", ""), "."},
		{nodeJoin("C:/x", "y/"), "C:/x/y/"},
		{nodeJoin("//server/share/project", "src"), "//server/share/project/src"},
		{nodeResolve("//server/share/project", "../../file.ts"), "//server/share/file.ts"},
		{nodeDirname("//server/share/project"), "//server/share/"},
		{nodeJoin("a", "..", ".."), ".."},
		{nodeJoin("/", "..", "a"), "/a"},
		{nodeResolve("/", "src/../app.ts"), "/app.ts"},
		{nodeResolve("/a/b", "../c"), "/a/c"},
		{nodeResolve("/a/b", "/x", "y"), "/x/y"},
		{nodeResolve("C:/a/", ""), "C:/a"},
		{nodeResolve("C:/"), "C:/"},
		{nodeDirname("/a/b"), "/a"},
		{nodeDirname("/a"), "/"},
		{nodeDirname("/"), "/"},
		{nodeDirname("C:/a"), "C:/"},
		{nodeDirname("C:/"), "C:/"},
		{nodeDirname("a"), "."},
		{nodeDirname("/a/b/"), "/a"},
		{nodeBasename("/a/b/"), "b"},
		{nodeBasename("/"), ""},
		{nodeRelative("/a/b", "/a/b/c/d"), "c/d"},
		{nodeRelative("/a/b", "/a/c"), "../c"},
		{nodeRelative("/a/b", "/a/b"), ""},
		{nodeRelative("/a/bc", "/a/b"), "../b"},
		{nodeRelative("/a", "/"), ".."},
		{nodeParseRoot("C:\\x\\y"), "C:/"},
	}
	for index, current := range joinCases {
		if current.got != current.want {
			t.Errorf("case %d: got %q, want %q", index, current.got, current.want)
		}
	}
	if !nodeIsAbsolute("C:\\x") || nodeIsAbsolute("x/y") || !nodeIsAbsolute("/x") {
		t.Error("nodeIsAbsolute")
	}
}

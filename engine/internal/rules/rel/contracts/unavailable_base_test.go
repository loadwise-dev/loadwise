package contracts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func removeBaseBlob(t *testing.T, directory string, file string) {
	t.Helper()
	object := gitIn(t, directory, "rev-parse", "HEAD:"+file)
	if err := os.Remove(filepath.Join(directory, ".git", "objects", object[:2], object[2:])); err != nil {
		t.Fatal(err)
	}
}

func TestAnUnreadableBaseOfARootOrImportIsNamedAndIncomplete(t *testing.T) {
	const router = "import { initTRPC } from '@trpc/server'; import { z } from 'zod'; import { input } from './input';\n" +
		"const t = initTRPC.create(); export const api = t.router({ get: t.procedure.input(input).query(() => null) });"
	const input = "import { z } from 'zod'; export const input = z.object({ id: z.string() });"
	const proto = `syntax = "proto3"; import "types.proto"; service Orders { rpc Get (Order) returns (Order); }`
	const types = `syntax = "proto3"; message Order { string id = 1; }`
	const controller = "import { Controller, Get } from '@nestjs/common';\nimport { UserDto } from './dto';\n" +
		"@Controller() export class UsersController { @Get() read(): UserDto { throw new Error(); } }"
	// git itself reads the base of a changed file, so only the base of an unchanged one can go missing under it.
	for _, test := range []struct {
		name          string
		base, changed map[string]string
		removed       string
	}{
		{"tRPC root", map[string]string{"api.ts": router, "input.ts": input},
			map[string]string{"input.ts": strings.Replace(input, "id:", "key:", 1), "new.ts": router}, "api.ts"},
		{"Protobuf root", map[string]string{"api.proto": proto, "types.proto": types},
			map[string]string{"types.proto": strings.Replace(types, "string id", "int64 id", 1), "new.proto": `syntax = "proto3";`}, "api.proto"},
		{"Protobuf import", map[string]string{"api.proto": proto, "types.proto": types},
			map[string]string{"api.proto": strings.Replace(proto, "rpc Get", "rpc List", 1)}, "types.proto"},
		{"DTO import", map[string]string{"users.controller.ts": controller, "dto/index.ts": "export class UserDto { name: string; }"},
			map[string]string{"users.controller.ts": controller + "\n// changed"}, "dto/index.ts"},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := committedProject(t, test.base)
			writeFiles(t, directory, test.changed)
			removeBaseBlob(t, directory, test.removed)
			report := checkedReport(t, directory)
			stderr := strings.Join(report.Stderr, "\n")
			if !report.Incomplete {
				t.Errorf("complete: %q", stderr)
			}
			if !strings.Contains(stderr, test.removed) {
				t.Errorf("%s is not named: %q", test.removed, stderr)
			}
			if strings.Contains(stderr, "new.ts") || strings.Contains(stderr, "new.proto") {
				t.Errorf("a new file has no baseline: %q", stderr)
			}
		})
	}
}

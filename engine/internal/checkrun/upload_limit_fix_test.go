package checkrun

import (
	"strings"
	"testing"
)

const nestInterceptorTypes = "export declare function FileInterceptor(field: string, options?: any): any;\n" +
	"export declare function FilesInterceptor(field: string, max?: number, options?: any): any;\n"

// The previewed edit of an upload without a size limit names the limit constant and needs review.
func TestUploadLimitFixPreviewsTheSizeLimitForReview(t *testing.T) {
	const imports = "import { FileInterceptor, FilesInterceptor } from '@nestjs/platform-express';\n"
	cases := []struct {
		name, call, after string
	}{
		{"no options", "export const a = FileInterceptor('file');", "export const a = FileInterceptor('file', { limits: { fileSize: MAX_UPLOAD_FILE_SIZE_BYTES } });"},
		{"options without limits", "export const a = FileInterceptor('file', { dest: 'x' });", "{ dest: 'x', limits: { fileSize: MAX_UPLOAD_FILE_SIZE_BYTES } }"},
		{"limits without fileSize", "export const a = FilesInterceptor('files', 3, { limits: { files: 3 } });", "{ limits: { files: 3, fileSize: MAX_UPLOAD_FILE_SIZE_BYTES } }"},
		{"multi-line literal", "export const a = FileInterceptor('file', {\n  dest: 'x',\n});", "dest: 'x',\nlimits: { fileSize: MAX_UPLOAD_FILE_SIZE_BYTES },"},
	}
	for _, test := range cases {
		findings := previewedFindings(t, "upload-without-size-limit", map[string]string{
			"node_modules/@nestjs/platform-express/index.d.ts": nestInterceptorTypes,
			"src/app.ts": imports + test.call + "\n",
		})
		if len(findings) != 1 || findings[0].Fix == nil {
			t.Fatalf("%s: %+v", test.name, findings)
		}
		fix := findings[0].Fix
		after := afterTexts(findings[0])
		if !fix.RequiresReview || !fix.RequiresExplicitSelection || !strings.Contains(fix.Note, "real upload") {
			t.Errorf("%s: %+v", test.name, fix)
		}
		if !strings.Contains(after, "const MAX_UPLOAD_FILE_SIZE_BYTES = 10 * 1024 * 1024;") || !strings.Contains(after, test.after) {
			t.Errorf("%s:\n%s", test.name, after)
		}
	}
}

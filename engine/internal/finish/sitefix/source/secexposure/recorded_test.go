package secexposure

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRecordedFixes(t *testing.T) {
	registry := func(string) sitefix.Registry { return Builders() }
	sourcetest.Run(t, sourcetest.Recorded(t, filepath.Join("testdata", "recorded")), registry).Report(t)
}

func TestCorpusFixes(t *testing.T) {
	calls := sourcetest.Corpus(t)
	if calls == nil {
		t.Skip("set LOADWISE_FINISH_GOLDEN to the recordings folder")
	}
	sourcetest.Run(t, calls, func(string) sitefix.Registry { return Builders() }).Report(t)
}

func TestHelmetImportKeepsTheCommentOfTheLastStatement(t *testing.T) {
	for _, style := range []struct{ first, added string }{
		{"import express from 'express';", "import helmet from 'helmet';"},
		{"const express = require('express');", "const helmet = require('helmet');"},
	} {
		text := style.first + " // eslint-disable-line\nconst app = express();\n"
		source := sitefix.NewFile("a.ts", "/a.ts", text, nil).Source
		edit, ok := helmetImportEdit(source, "\n", tsx.Statements(source.AsNode())[1])
		if at := strings.Index(text, "\n"); !ok || edit.Start != at || edit.NewText != "\n"+style.added {
			t.Errorf("%s: got %+v %v", style.first, edit, ok)
		}
	}
}

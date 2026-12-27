package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sh-sunfaded/go-text-lint/lint"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	table, err := lint.LoadDefaultTables()
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Linter: lint.New(table), AIName: "none", Version: "test", MaxFileBytes: 1024}
}

func TestInspectFilePolicy(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	must(t, os.WriteFile(filepath.Join(root, "ok.txt"), []byte("この文字は选です"), 0o600))
	must(t, os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	must(t, os.WriteFile(filepath.Join(root, "sub", "deep.md"), []byte("ＡＢＣ"), 0o600))
	must(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600))
	must(t, os.WriteFile(filepath.Join(root, "big.txt"), []byte(strings.Repeat("あ", 1000)), 0o600))
	must(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "link.txt")))

	svc := newTestService(t)
	ctx := context.Background()

	if _, err := svc.InspectFile(ctx, "ok.txt", InspectRequest{}); !errors.Is(err, ErrFileAccessOff) {
		t.Errorf("no FILE_ROOT: err = %v", err)
	}

	svc.FileRoot = root
	res, err := svc.InspectFile(ctx, "ok.txt", InspectRequest{})
	if err != nil || res.CorrectedContent != "この文字は選です" || len(res.Issues) != 1 || res.Path != "ok.txt" {
		t.Errorf("relative: res = %+v, err = %v", res, err)
	}
	res, err = svc.InspectFile(ctx, filepath.Join(root, "sub", "deep.md"), InspectRequest{})
	if err != nil || res.CorrectedContent != "ABC" || res.Path != "sub/deep.md" {
		t.Errorf("absolute inside: res = %+v, err = %v", res, err)
	}

	for path, want := range map[string]error{
		"../" + filepath.Base(outside) + "/secret.txt": ErrOutsideRoot,
		filepath.Join(outside, "secret.txt"):           ErrOutsideRoot,
		"sub/../../etc/passwd":                         ErrOutsideRoot,
		"link.txt":                                     ErrOutsideRoot,
		"missing.txt":                                  ErrNotFound,
		"big.txt":                                      ErrTooLarge,
		"":                                             ErrInvalidInput,
		"sub":                                          ErrInvalidInput,
	} {
		if _, err := svc.InspectFile(ctx, path, InspectRequest{}); !errors.Is(err, want) {
			t.Errorf("%q: err = %v, want %v", path, err, want)
		}
	}
}

func TestInspectTextValidation(t *testing.T) {
	svc := newTestService(t)
	svc.MaxTextBytes = 10
	ctx := context.Background()
	if _, err := svc.InspectText(ctx, strings.Repeat("a", 11), InspectRequest{}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v", err)
	}
	if _, err := svc.InspectText(ctx, "a", InspectRequest{MinConfidence: 2}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("err = %v", err)
	}
	if _, err := svc.InspectText(ctx, "a", InspectRequest{Types: []string{"nope"}}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("err = %v", err)
	}
	res, err := svc.InspectText(ctx, "", InspectRequest{})
	if err != nil || res.Issues == nil || len(res.Issues) != 0 {
		t.Errorf("empty text: %+v, %v", res, err)
	}
}

func TestAddTermPersists(t *testing.T) {
	svc := newTestService(t)
	svc.UserDictPath = filepath.Join(t.TempDir(), "user.txt")

	e, err := svc.AddTerm("ﾃｽﾄ", "", "テスト")
	if err != nil || e.Type != lint.SimplifiedChinese {
		t.Fatalf("e = %+v, err = %v", e, err)
	}
	if _, err := svc.AddTerm("x", "bogus", "y"); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("err = %v", err)
	}
	data, err := os.ReadFile(svc.UserDictPath)
	if err != nil || string(data) != "ﾃｽﾄ→テスト\tsimplified_chinese\n" {
		t.Errorf("file = %q, err = %v", data, err)
	}

	reloaded := lint.NewSIMPTable()
	must(t, reloaded.LoadUserFile(svc.UserDictPath))
	if _, ok := reloaded.Lookup("ﾃｽﾄ"); !ok {
		t.Error("term not reloaded")
	}

	d := svc.Dict()
	if len(d.UserTerms) != 1 || len(d.SimpTable) == 0 || len(d.TradTable) == 0 || d.ScriptRanges["korean"] == "" {
		t.Errorf("dict = %+v", d.UserTerms)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

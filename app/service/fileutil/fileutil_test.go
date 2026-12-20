package fileutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spark/app/service/types"
)

func TestSortEntries(t *testing.T) {
	entries := []types.FileEntry{
		{Name: "file10.txt"},
		{Name: "zdir", IsDir: true},
		{Name: "File2.txt"},
		{Name: "adir", IsDir: true},
		{Name: "file1.txt"},
	}
	SortEntries(entries)
	want := []string{"adir", "zdir", "file1.txt", "File2.txt", "file10.txt"}
	for i, name := range want {
		if entries[i].Name != name {
			got := make([]string, len(entries))
			for j, e := range entries {
				got[j] = e.Name
			}
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

func TestSHA256(t *testing.T) {
	const want = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	got, err := ReaderSHA256(strings.NewReader("abc"))
	if err != nil || got != want {
		t.Fatalf("ReaderSHA256(abc) = %q, %v; want %q", got, err, want)
	}
	p := filepath.Join(t.TempDir(), "data.bin")
	if err := os.WriteFile(p, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = FileSHA256(p)
	if err != nil || got != want {
		t.Fatalf("FileSHA256 = %q, %v; want %q", got, err, want)
	}
	if _, err := FileSHA256(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing file should fail")
	}
}
